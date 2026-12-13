import { useId } from "react";
import { Loader2, Radar, Search } from "lucide-react";
import { searchShares } from "../../lib/api";
import { Button } from "../../components/ui/button";
import { Field, FieldLabel } from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../../components/ui/select";
import { SwitchField } from "../../components/SwitchField";
import { PageSection } from "../../components/PageSection";
import { useToast } from "../../components/ToastProvider";
import { useAsyncAction } from "./useAsyncAction";
import { useSettings } from "./SettingsContext";

const PansouModeOptions = [
  { value: "auto", label: "自动（跟随服务端）" },
  { value: "embedded", label: "内置（需服务端支持）" },
  { value: "remote", label: "远程（remote）" },
] as const;

/** 服务端可能把提示下发成数组，也可能只给一条字符串。 */
function pansouNotices(value: string[] | string | undefined): string[] {
  if (!value) return [];
  return Array.isArray(value) ? value : [value];
}

function SourceTextField({
  label,
  value,
  onChange,
  secret = false,
  mono = false,
}: {
  label: string;
  value: string;
  onChange: (next: string) => void;
  secret?: boolean;
  mono?: boolean;
}) {
  const id = useId();
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Input
        id={id}
        type={secret ? "password" : "text"}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        className={mono ? "font-mono text-[12px]" : undefined}
      />
    </Field>
  );
}

export function SourceSection() {
  const { config, updateSource, detection } = useSettings();
  const notify = useToast();
  const [testing, runTest] = useAsyncAction();
  const modeId = useId();
  const pansouMode =
    config.source.pansou.mode === "embedded" ||
    config.source.pansou.mode === "remote"
      ? config.source.pansou.mode
      : "auto";
  const notices = pansouNotices(config.source.pansou.notices);

  const testSearch = () =>
    runTest(async () => {
      try {
        const result = await searchShares("测试");
        const suffix = result.messages.length
          ? `（${result.messages.join("；")}）`
          : "";
        notify(`搜索源返回 ${result.results.length} 条候选${suffix}`, "ok");
      } catch (cause) {
        notify(cause instanceof Error ? cause.message : "搜索失败", "error");
      }
    });

  return (
    <PageSection
      id="settings-source"
      title="搜索源"
      description="任务名称搜索会并行查询已启用的源，并按发布时间排序去重。"
      action={
        <div className="flex items-center gap-2">
          <Button
            variant="ghost"
            size="sm"
            disabled={detection.searchBusy}
            onClick={() => void detection.runSearch()}
          >
            {detection.searchBusy ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <Radar className="h-3.5 w-3.5" />
            )}
            自动识别
          </Button>
          <Button
            variant="secondary"
            size="sm"
            disabled={testing}
            onClick={() => void testSearch()}
          >
            {testing ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <Search className="h-3.5 w-3.5" />
            )}
            测试搜索
          </Button>
        </div>
      }
    >
      <div className="space-y-4">
        {detection.searchNote ? (
          <div className="rounded-md bg-line-soft/50 px-3 py-2 text-[12px] text-muted-ink">
            {detection.searchNote}
          </div>
        ) : null}
        <div className="rounded-md bg-line-soft/50 px-3 py-2.5">
          <SwitchField
            label="CloudSaver"
            description="需要服务器地址与账号；token 失效时自动重新登录。"
            checked={config.source.cloudsaver.enable}
            onCheckedChange={(checked) =>
              updateSource("cloudsaver", "enable", checked)
            }
          />
          <div className="grid gap-2 md:grid-cols-2">
            <SourceTextField
              label="服务器"
              mono
              value={config.source.cloudsaver.server}
              onChange={(next) => updateSource("cloudsaver", "server", next)}
            />
            <SourceTextField
              label="用户名"
              value={config.source.cloudsaver.username}
              onChange={(next) => updateSource("cloudsaver", "username", next)}
            />
            <SourceTextField
              label="密码"
              secret
              value={config.source.cloudsaver.password}
              onChange={(next) => updateSource("cloudsaver", "password", next)}
            />
            <SourceTextField
              label="Token"
              secret
              value={config.source.cloudsaver.token}
              onChange={(next) => updateSource("cloudsaver", "token", next)}
            />
          </div>
        </div>
        <div className="rounded-md bg-line-soft/50 px-3 py-2.5">
          <SwitchField
            label="PanSou"
            description="只需服务器地址；按关键词返回夸克网盘分享。"
            checked={config.source.pansou.enable}
            onCheckedChange={(checked) =>
              updateSource("pansou", "enable", checked)
            }
          />
          <div className="grid gap-2 md:grid-cols-2">
            <SourceTextField
              label="服务器"
              mono
              value={config.source.pansou.server}
              onChange={(next) => updateSource("pansou", "server", next)}
            />
            <Field>
              <FieldLabel htmlFor={modeId}>运行模式</FieldLabel>
              <Select
                value={pansouMode}
                items={PansouModeOptions}
                onValueChange={(value) =>
                  // 空串表示「跟随服务端」，不改变后端 config 结构。
                  updateSource("pansou", "mode", value === "auto" ? "" : value)
                }
              >
                <SelectTrigger id={modeId} className="h-8" aria-label="PanSou 运行模式">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {PansouModeOptions.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
          </div>
          <p className="mt-1 text-[12px] leading-4 text-muted-ink">
            「内置」在 QAS 进程内直接搜索，省掉一个容器；「远程」沿用今天的
            HTTP 适配器。服务端不支持内置时会回退到远程。
          </p>
          {notices.length > 0 ? (
            <div className="mt-2 space-y-1 rounded border border-line bg-panel px-2.5 py-1.5 text-[12px] text-muted-ink">
              {notices.map((notice, index) => (
                <div key={`${index}-${notice}`}>{notice}</div>
              ))}
            </div>
          ) : null}
        </div>
      </div>
    </PageSection>
  );
}
