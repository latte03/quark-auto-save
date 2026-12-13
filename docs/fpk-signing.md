# fpk 签名与出包

fnOS 1.3+ 要求 .fpk 带开发者签名才能上架；手动安装时也会做安全校验，未签名包会被提示或拒装。
本文只讲**本仓库怎么出签名包**，证书申请流程见官方文档：
<https://developer.fnnas.com/docs/quick-started/app-signing/>

## 签名材料放在哪

本机：`C:\Users\admin1\.fnos-signing\`

| 文件 | 用途 | 能进仓库吗 |
| --- | --- | --- |
| `developer.key` | RSA 私钥，签名用 | **绝对不能**（泄露等于别人能冒名发版） |
| `developer.crt` | 平台签发的证书（当前有效期 2026-12-09 → 2027-12-09） | 不必进仓库；它会自动进 .fpk 的 `META-INF/` |
| `developer.csr` | 申请证书时的请求文件 | 不必，留着换证时对照 |

仓库里没有任何签名材料，`.gitignore` 也不依赖它——出包时用路径显式传入，不往仓库里拷。

## 出签名包（推荐：WSL）

**当前策略（2026-12-13 定）**：方案 A —— 私钥只留在本机，正式包在本机/WSL 签；
GitHub Actions 只出未签名调试包（`QAS_SIGN: "0"`）。理由：仓库是公开仓库，
把私钥放进 Actions secrets 后，任何拿到仓库写权限或 workflow 权限的人都能取走它，
而发布频率并不需要这份自动化。

```bash
# 需要 fnpack >= 1.3.3（带 cert / --nosign / --key / --cert）
wsl -d Ubuntu -e bash -lc '
  export PATH=$HOME/.local/go/bin:$PATH
  cd /mnt/e/dev/quark-auto-save
  QAS_SIGN_DIR=/mnt/c/Users/admin1/.fnos-signing \
  FNPACK=$HOME/.local/bin/fnpack133 \
  bash poc/fnos/build.sh'
```

产物：`dist/qas_<version>_x86.fpk`，包内会多出三样东西（fnpack 自动生成，不要手改）：

```
META-INF/signature.json    # version/algorithm/certificate_sha256/signature
META-INF/checksums.json    # version/hash/files
META-INF/developer.crt     # 与签名私钥配套的证书
```

`build.sh` 的签名相关开关：

| 变量 | 作用 |
| --- | --- |
| `QAS_SIGN_DIR` | 签名材料目录，默认 `$HOME/.fnos-signing` |
| `QAS_SIGN_KEY` / `QAS_SIGN_CERT` | 单独指定私钥/证书（优先于 `QAS_SIGN_DIR`） |
| `QAS_SIGN=0` | 打**未签名**包（`--nosign`），仅本地调试；fnpack 会打印 "Do not distribute" |

默认（不设 `QAS_SIGN`）**必须签名**：找不到私钥/证书会直接失败退出，避免把未签名包当可安装包发出去。

## 怎么验签名

```bash
# 1) 包内三件套齐不齐
tar -tf dist/qas_0.5.0_x86.fpk | grep META-INF

# 2) 包内证书是不是你本机那张（比对 sha256 指纹）
mkdir -p /tmp/sigcheck && tar -xf dist/qas_0.5.0_x86.fpk -C /tmp/sigcheck META-INF/developer.crt
openssl x509 -in /tmp/sigcheck/META-INF/developer.crt -noout -fingerprint -sha256 -subject -dates
openssl x509 -in /mnt/c/Users/admin1/.fnos-signing/developer.crt -noout -fingerprint -sha256

# 3) 签名结构
python3 -c "import json;print(json.load(open('/tmp/sigcheck/META-INF/signature.json')).keys())"
```

2026-12-13 实测（`0.5.0`，5 981 317 B）：包内证书与 `C:\Users\admin1\.fnos-signing\developer.crt`
的 sha256 指纹一致（`13:1C:8A:…:88:D6`），`signature.json` 含
`version/algorithm/certificate_sha256/signature`，`checksums.json` 含 `version/hash/files`。
同一份内容签名约 +3 KB（`0.4.4` 实测 5 978 238 B → 5 981 096 B）。

## 三条不能混用的路径

| 场景 | 用法 | 结果 |
| --- | --- | --- |
| 本机/WSL 出正式包 | `QAS_SIGN_DIR=… bash poc/fnos/build.sh` | 已签名，可上架/手动安装 |
| 本地调试 | `QAS_SIGN=0 bash poc/fnos/build.sh` | 未签名，`--nosign` |
| `QAS_FPK_NAS=1`（在 NAS 上组装） | 自动 `--nosign` | 未签名。**私钥不外传**，这条路径只用于"权限位真实"的调试包 |
| GitHub Actions（`build-fpk.yml`） | 自动 `QAS_SIGN=0` | 未签名调试产物；要正式包请在本机签 |

**Windows(MSYS) 上不能签名**：`build.sh` 在 Windows 会走 `fix_modes` 重写外层 tar 头，签名会因此失效，
所以脚本遇到"Windows + 签名"直接报错退出，提示改用 WSL。

## 换证/续签

证书过期或被注销后：在新目录重新生成私钥与 CSR（不要复用旧私钥）→ 开发者中心上传 CSR、下载新证书 →
把新的 `developer.key`/`developer.crt` 放进签名材料目录（或用 `QAS_SIGN_KEY`/`QAS_SIGN_CERT` 指向新文件）→
重新出包。

我们**不使用** `fnpack cert import`：那样会把私钥再拷进 fnpack 的全局配置里（WSL 里多一份私钥副本）。
打包时 `--key/--cert` 显式传入，机器上只需要签名材料目录这一份私钥。

## 常见失败

| 现象 | 原因 / 处理 |
| --- | --- |
| `flag provided but not defined: -cert` 之类 | fnpack 太旧：必须 1.3.3+（旧版的包也会被当前 fnOS 拒绝） |
| `✗ 找不到签名私钥` | `QAS_SIGN_DIR` 没指对，或没设；只想调试就 `QAS_SIGN=0` |
| 装到 NAS 提示签名校验失败 | 包是 `--nosign` 打的，或证书/私钥不是同一批；用本机签名包重装 |
| 上架被拒"证书不属于当前开发者" | 签名用的证书与登录开发者中心账号不一致 |

## 相关文件

- 出包脚本：`poc/fnos/build.sh`（签名逻辑在最上方"签名"段）
- CI：`.github/workflows/build-fpk.yml`（`QAS_SIGN: "0"`，fnpack 已升到 1.3.3）
- 包清单：`poc/fnos/manifest`（版本号，签名不改它）
