import { useState } from "react";
import {
  CloudUpload,
  FolderOpen,
  HardDrive,
  Link2,
  Loader2,
  Plus,
  Search,
  TriangleAlert,
} from "lucide-react";
import { pickSharedDirectory } from "../../lib/trim";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import {
  Field,
  FieldDescription,
  FieldLabel,
} from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import { SwitchField } from "../../components/SwitchField";
import { Tabs, TabsList, TabsTrigger } from "../../components/ui/tabs";
import { useToast } from "../../components/ToastProvider";
import { LocalDirDialog } from "../LocalDirDialog";
import { sectionTitle } from "./constants";
import { useTaskDraftContext } from "./TaskDraftContext";
import {
  searchResultKey,
  supportsQuarkTaskActions,
} from "../search/model";

export function BasicInfoSection() {
  const {
    draft,
    update,
    search,
    link,
    searchReady,
    onOpenSettings,
    openPicker,
  } = useTaskDraftContext();
  const notify = useToast();
  const [pickingLocal, setPickingLocal] = useState(false);
  const [localPickerOpen, setLocalPickerOpen] = useState(false);
  // 固定 id 供表单校验失败时 scrollIntoView 定位。
  const downloadDirId = "download-dir";
  const downloadOnly = Boolean(draft.download_only);
  const watchMode = Boolean(draft.watch);

  const pickLocalDirectory = async () => {
    setPickingLocal(true);
    try {
      const dir = await pickSharedDirectory();
      if (!dir) return;
      update("local_download", {
        ...(draft.local_download ?? { enable: true }),
        enable: true,
        dir,
      });
    } catch (cause) {
      notify(
        cause instanceof Error ? cause.message : "无法打开飞牛目录选择器",
        "warn",
      );
    } finally {
      setPickingLocal(false);
    }
  };

  return (
    <section className="space-y-3">
      {!downloadOnly && !watchMode && draft.shareurl_ban ? (
        <div className="flex items-start gap-2 rounded-md border border-danger/20 bg-danger-soft px-3 py-2.5 text-danger">
          <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0" />
          <div className="min-w-0 flex-1 text-[12px] leading-5">
            <b className="font-semibold">该分享链接已失效</b>
            <div className="opacity-80">{draft.shareurl_ban}</div>
          </div>
          <Button
            variant="destructive"
            size="sm"
            onClick={() => search.setShow(true)}
          >
            查找替换
          </Button>
        </div>
      ) : null}

      <div className="flex items-center justify-between">
        <h3 className={sectionTitle}>基本信息</h3>
        {downloadOnly || watchMode ? null : (
          <Badge
            variant={
              link.state === "bad"
                ? "danger"
                : link.state === "ok"
                  ? "ok"
                  : "neutral"
            }
          >
            {link.state === "bad"
              ? "链接异常"
              : link.state === "ok"
                ? "链接有效"
                : "未验证"}
          </Badge>
        )}
      </div>
      <Field>
        <FieldLabel>任务类型</FieldLabel>
        <Tabs
          value={downloadOnly ? "download" : watchMode ? "watch" : "transfer"}
          onValueChange={(value) => {
            const next = value === "download";
            if (value === "watch") {
              update("download_only", false);
              update("watch", {
                ...(draft.watch ?? {}),
                title: draft.watch?.title || draft.taskname,
                exclude_words:
                  draft.watch?.exclude_words ||
                  "预告,花絮,解说,速看,片段,片花",
              });
              update("shareurl", "");
              update("episodes", undefined);
              link.reset();
            } else {
              update("watch", undefined);
              update("download_only", next);
            }
            if (next) {
              // 仅下载任务强制开启本地下载，目录就是它的落点。
              update("local_download", {
                ...(draft.local_download ?? {}),
                enable: true,
              });
            }
          }}
        >
          <TabsList className="w-full">
            <TabsTrigger
              value="transfer"
              className="text-[12px]"
              icon={<CloudUpload />}
            >
              转存任务
            </TabsTrigger>
            <TabsTrigger
              value="watch"
              className="text-[12px]"
              icon={<Search />}
            >
              追更任务
            </TabsTrigger>
            <TabsTrigger
              value="download"
              className="text-[12px]"
              icon={<HardDrive />}
            >
              仅下载
            </TabsTrigger>
          </TabsList>
        </Tabs>
        <FieldDescription>
          {downloadOnly
            ? "不填分享链接：定时扫描网盘源目录，把本地缺少的文件下载到 NAS。"
            : watchMode
              ? "输入片名、年份和跳过集；每次运行搜索并只补云端目录缺失的集。"
            : "按分享链接转存新文件到网盘保存目录，可选下载到 NAS。"}
        </FieldDescription>
      </Field>
      <Field>
        <FieldLabel htmlFor="taskname">任务名称</FieldLabel>
        <Input
          id="taskname"
          value={draft.taskname}
          onChange={(event) => {
            update("taskname", event.target.value);
            if (watchMode && !draft.watch?.title?.trim()) {
              update("watch", {
                ...(draft.watch ?? {}),
                title: event.target.value,
              });
            }
          }}
          placeholder="例如：黑镜"
        />
      </Field>
      {downloadOnly || watchMode ? null : (
        <Field>
          <FieldLabel htmlFor="shareurl">分享链接</FieldLabel>
          <div className="flex items-center gap-1.5">
            <Input
              id="shareurl"
              value={draft.shareurl}
              onChange={(event) => {
                update("shareurl", event.target.value);
                link.reset();
              }}
              placeholder="https://pan.quark.cn/s/..."
            />
            <Button
              variant="secondary"
              size="icon"
              aria-label="验证链接"
              disabled={link.validating}
              onClick={() => void link.validate(draft.shareurl)}
            >
              {link.validating ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Link2 className="h-3.5 w-3.5" />
              )}
            </Button>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => search.setShow(true)}
            >
              <Search className="h-3.5 w-3.5" />
              搜索
            </Button>
          </div>
          <FieldDescription>
            支持子目录链接与提取码链接。链接失效时，任务会被标记并跳过转存。
          </FieldDescription>
        </Field>
      )}

      {!downloadOnly && search.show ? (
        <div className="rounded-md border border-line bg-line-soft/40 p-3">
          {!searchReady ? (
            <div className="flex items-start gap-2.5">
              <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-warn" />
              <div className="min-w-0 flex-1">
                <div className="text-[12px] font-medium text-ink">
                  还没有可用的搜索源
                </div>
                <div className="mt-0.5 text-[12px] text-muted-ink">
                  先到设置里启用下歌吧、PanSou 或 CloudSaver；本地服务可以直接点「自动识别」。
                </div>
                <div className="mt-2.5 flex items-center gap-2">
                  <Button size="sm" onClick={onOpenSettings}>
                    去设置搜索源
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => search.setShow(false)}
                  >
                    收起
                  </Button>
                </div>
              </div>
            </div>
          ) : (
            <>
              <div className="flex items-center gap-2">
                <Search className="h-3.5 w-3.5 text-subtle" />
                <Input
                  value={search.query}
                  onChange={(event) => search.setQuery(event.target.value)}
                  placeholder="搜索资源，例如：黑镜"
                  aria-label="搜索资源"
                  className="h-7"
                />
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => search.setShow(false)}
                >
                  收起
                </Button>
              </div>
              <div className="mt-2 space-y-1.5">
                {search.searching ? (
                  <div className="flex items-center gap-2 px-1 py-2 text-[12px] text-subtle">
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    正在搜索…
                  </div>
                ) : null}
                {!search.searching && search.messages.length > 0 ? (
                  <div className="rounded border border-warn/30 bg-warn-soft px-2.5 py-1.5 text-[12px] text-warn">
                    {search.messages.join("；")}
                  </div>
                ) : null}
                {!search.searching &&
                search.query.trim() &&
                search.hits.length === 0 &&
                search.messages.length === 0 ? (
                  <div className="px-1 py-2 text-[12px] text-subtle">
                    没有找到相关分享。
                  </div>
                ) : null}
                {!search.searching && search.hits.length > 0 ? (
                  <div className="px-1 text-[12px] text-subtle">
                    点击夸克候选可预览分享文件；其他网盘请到盘搜页复制链接。
                  </div>
                ) : null}
                {search.resolveError ? (
                  <div className="rounded border border-warn/30 bg-warn-soft px-2.5 py-1.5 text-[12px] text-warn">
                    {search.resolveError}
                  </div>
                ) : null}
                {search.hits.map((hit) => {
                  const key = searchResultKey(hit);
                  const taskCompatible = supportsQuarkTaskActions(hit);
                  const resolving = search.resolvingKey === key;
                  return (
                    <button
                      key={key}
                      type="button"
                      disabled={!taskCompatible || resolving}
                      title={
                        taskCompatible
                          ? "点击预览分享文件"
                          : "下歌吧当前仅支持复制非夸克链接"
                      }
                      className="flex w-full items-start gap-2 rounded border border-transparent bg-panel px-2.5 py-2 text-left transition-colors hover:border-brand/30 hover:bg-brand-soft/40 disabled:cursor-not-allowed disabled:opacity-60"
                      onClick={() => void search.openPreview(hit)}
                    >
                      <span
                        className={`mt-1 h-1.5 w-1.5 shrink-0 rounded-full ${
                          taskCompatible ? "bg-ok" : "bg-line"
                        }`}
                      />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-[12px] font-medium text-ink">
                          {hit.taskname}
                        </span>
                        <span className="mt-0.5 block truncate text-[12px] text-muted-ink">
                          {hit.content}
                        </span>
                      </span>
                      {resolving ? (
                        <Loader2 className="mt-0.5 h-3.5 w-3.5 shrink-0 animate-spin text-subtle" />
                      ) : null}
                      <span className="shrink-0 font-mono text-[12px] text-subtle">
                        {!taskCompatible
                          ? "仅盘搜可复制"
                          : hit.channel || hit.source}
                      </span>
                    </button>
                  );
                })}
              </div>
            </>
          )}
        </div>
      ) : null}

      <Field>
        <FieldLabel htmlFor="savepath">
          {downloadOnly ? "网盘源目录" : "保存路径"}
        </FieldLabel>
        <div className="flex items-center gap-1.5">
          <Input
            id="savepath"
            value={draft.savepath}
            onChange={(event) => update("savepath", event.target.value)}
            placeholder={downloadOnly ? "/video/tv/已有目录" : "/video/tv/..."}
          />
          <Button
            variant="secondary"
            size="sm"
            onClick={() => openPicker("savepath")}
          >
            <FolderOpen className="h-3.5 w-3.5" />
            选择
          </Button>
        </div>
        {downloadOnly ? (
          <FieldDescription>
            要同步到本地的网盘目录，递归扫描其中的文件。
          </FieldDescription>
        ) : null}
      </Field>
      {downloadOnly ? null : (
        <SwitchField
          label="下载到 NAS"
          description="转存后把云端保存目录里本地缺少的文件拉取到本地目录。"
          checked={Boolean(draft.local_download?.enable)}
          onCheckedChange={(checked) =>
            update("local_download", {
              ...(draft.local_download ?? {}),
              enable: checked,
            })
          }
        />
      )}
      {downloadOnly || draft.local_download?.enable ? (
        <>
          <Field>
            <FieldLabel htmlFor={downloadDirId}>下载目录</FieldLabel>
            <div className="flex items-center gap-1.5">
              <Input
                id={downloadDirId}
                value={draft.local_download?.dir ?? ""}
                onChange={(event) =>
                  update("local_download", {
                    enable: true,
                    ...(draft.local_download ?? {}),
                    dir: event.target.value,
                  })
                }
                placeholder="/vol2/1000/影视"
              />
              <Button
                variant="secondary"
                size="sm"
                onClick={() => setLocalPickerOpen(true)}
              >
                <FolderOpen className="h-3.5 w-3.5" />
                选择目录
              </Button>
              <Button
                variant="ghost"
                size="sm"
                disabled={pickingLocal}
                onClick={() => void pickLocalDirectory()}
              >
                {pickingLocal ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Plus className="h-3.5 w-3.5" />
                )}
                新增授权
              </Button>
            </div>
            <FieldDescription>留空使用设置里的默认目录。</FieldDescription>
          </Field>
          <SwitchField
            label="覆盖同名文件"
            description="本地已存在同名文件时重新下载；关闭时保留已有文件。"
            checked={Boolean(draft.local_download?.overwrite)}
            onCheckedChange={(checked) =>
              update("local_download", {
                enable: true,
                ...(draft.local_download ?? {}),
                overwrite: checked,
              })
            }
          />
        </>
      ) : null}

      <LocalDirDialog
        open={localPickerOpen}
        initial={draft.local_download?.dir}
        onOpenChange={setLocalPickerOpen}
        onSelect={(path) => {
          update("local_download", {
            enable: true,
            ...(draft.local_download ?? {}),
            dir: path,
          });
          notify(`下载目录已设为 ${path}`, "ok");
        }}
      />
    </section>
  );
}
