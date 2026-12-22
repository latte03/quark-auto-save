import { useState } from "react";
import { EyeIcon, EyeOffIcon } from "lucide-react";
import { AlertStrip } from "../../components/AlertStrip";
import { SwitchField } from "../../components/SwitchField";
import { Button } from "../../components/ui/button";
import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockContent,
  CodeBlockCopyButton,
  CodeBlockHeader,
  CodeBlockTitle,
} from "../../components/ui/code-block";
import { Field, FieldDescription, FieldLabel } from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import { PageSection } from "../../components/PageSection";
import { useSettingsSelector } from "./SettingsContext";

// 生产环境控制台与 API 同源；开发模式下 Vite 只代理 /api，外部客户端要直连后端地址。
function mcpEndpoint() {
  if (typeof window === "undefined") return "/mcp";
  return `${window.location.origin}/mcp`;
}

export function AccessSection() {
  const apiToken = useSettingsSelector((value) => value.config.api_token);
  const network = useSettingsSelector((value) => value.config.network);
  const update = useSettingsSelector((value) => value.update);
  const [reveal, setReveal] = useState(false);
  const endpoint = mcpEndpoint();
  const snippet = JSON.stringify(
    {
      mcpServers: {
        qas: {
          url: endpoint,
          headers: { Authorization: `Bearer ${apiToken}` },
        },
      },
    },
    null,
    2,
  );

  return (
    <PageSection
      id="settings-access"
      title="外部接入"
      description="把 MCP 端点与 API token 填进 Claude Code / Cursor 等客户端，即可用外部 Agent 管理任务。"
    >
      <div className="max-w-xl space-y-4">
        <Field>
          <FieldLabel htmlFor="mcp-endpoint">MCP 端点</FieldLabel>
          <div className="flex gap-2">
            <Input
              id="mcp-endpoint"
              readOnly
              value={endpoint}
              className="font-mono"
            />
            <CodeBlockCopyButton value={endpoint} variant="outline" />
          </div>
          <FieldDescription>
            Streamable HTTP 传输，协议 2025-06-18。开发模式下前端地址只代理
            /api，外部客户端应直连后端（默认 http://127.0.0.1:8710/mcp）。
          </FieldDescription>
        </Field>

        <Field>
          <FieldLabel htmlFor="api-token">API Token</FieldLabel>
          <div className="flex gap-2">
            <Input
              id="api-token"
              readOnly
              type={reveal ? "text" : "password"}
              value={apiToken}
              className="font-mono"
            />
            <Button
              type="button"
              variant="outline"
              size="icon"
              aria-label={reveal ? "隐藏 Token" : "显示 Token"}
              onClick={() => setReveal((value) => !value)}
            >
              {reveal ? <EyeOffIcon /> : <EyeIcon />}
            </Button>
            <CodeBlockCopyButton value={apiToken} variant="outline" />
          </div>
          <FieldDescription>
            由 WebUI 账号密码派生，修改密码后失效，需要重新配置外部客户端；权限与
            WebUI 登录相同，请勿外传。
          </FieldDescription>
        </Field>

        <Field>
          <FieldLabel>客户端配置示例</FieldLabel>
          <CodeBlock>
            <CodeBlockHeader>
              <CodeBlockTitle>mcp.json</CodeBlockTitle>
              <CodeBlockActions>
                <CodeBlockCopyButton value={snippet} />
              </CodeBlockActions>
            </CodeBlockHeader>
            <CodeBlockContent wrap>
              {snippet}
            </CodeBlockContent>
          </CodeBlock>
          <FieldDescription>
            也可以用命令行添加：<code>claude mcp add --transport http qas {"<端点>"} --header "Authorization: Bearer {"<token>"}"</code>
          </FieldDescription>
        </Field>

        <Field>
          <SwitchField
            label="IPv6 双栈监听（高风险，默认关闭）"
            checked={network?.listen_ipv6 ?? false}
            onCheckedChange={(checked) =>
              update("network", {
                ...(network ?? { listen_ipv6: false }),
                listen_ipv6: checked,
              })
            }
            description={
              <>
                默认关闭时只监听 IPv4，不会在 IPv6 上开放 8710。开启并保存后需重启应用或服务才会以双栈（IPv4 + IPv6）重新监听；在公网 IPv6 可达的网络中，登录页与
                /mcp 端点可能被直接访问，且本服务没有 IP 白名单。仅确有 IPv6 访问需求时开启，并自行用防火墙、反向代理与强密码限制来源。
              </>
            }
          />
          {network?.listen_ipv6 ? (
            <AlertStrip
              tone="danger"
              title="已选择开启 IPv6 双栈监听（保存并重启后生效）"
              description="8710 端口可能直接暴露到公网 IPv6，请先确认已有防火墙或反向代理限制访问来源。"
            />
          ) : null}
        </Field>
      </div>
    </PageSection>
  );
}
