import { useEffect, useId, useState } from "react";
import {
  Cloud,
  Globe2,
  Loader2,
  Radar,
  Search,
  type LucideIcon,
} from "lucide-react";
import { searchShares } from "../../lib/api";
import type { PansouEmbeddedConfig } from "../../lib/types";
import { Button } from "../../components/ui/button";
import { Field, FieldDescription, FieldLabel } from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../../components/ui/select";
import { Switch } from "../../components/ui/switch";
import { PageSection } from "../../components/PageSection";
import { useToast } from "../../components/ToastProvider";
import {
  channelsToText,
  EMBEDDED_CHANNELS_HINT,
  EMBEDDED_FIELDS,
  EMBEDDED_RESTART_HINT,
  PANSOU_MODE_OPTIONS,
  parseNumberInput,
  pluginCatalog,
  readPansou,
  textToChannels,
  writePlugins,
  writePansou,
  type EmbeddedNumberKey,
} from "./pansouConfig";
import { PansouPluginsField } from "./PansouPluginsField";
import { SettingsAccordion } from "./SettingsAccordion";
import { useAsyncAction } from "./useAsyncAction";
import { useSettingsSelector } from "./SettingsContext";

type SourceKey = "cloudsaver" | "pansou" | "xiageba";

function SourcePanel({
  label,
  description,
  icon: Icon,
  enabled,
  open,
  onToggle,
  onEnabledChange,
  children,
}: {
  label: string;
  description: string;
  icon: LucideIcon;
  enabled: boolean;
  open: boolean;
  onToggle: () => void;
  onEnabledChange: (checked: boolean) => void;
  children: React.ReactNode;
}) {
  return (
    <SettingsAccordion
      title={label}
      description={description}
      icon={Icon}
      status={{
        label: enabled ? "已启用" : "未启用",
        tone: enabled ? "info" : "neutral",
      }}
      open={open}
      onToggle={onToggle}
      trailing={
        <Switch
          aria-label={`启用${label}`}
          checked={enabled}
          onCheckedChange={onEnabledChange}
        />
      }
    >
      {children}
    </SettingsAccordion>
  );
}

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

/**
 * 内置参数的数字输入：本地留一份文本，失焦/回车才落盘，避免半截数字
 * （比如想输 128 时中间的 "1"）被当成配置保存。清空 = 删键 = 用服务端默认。
 */
function PansouNumberField({
  field,
  value,
  onCommit,
}: {
  field: (typeof EMBEDDED_FIELDS)[number];
  value?: number;
  onCommit: (value: number | undefined) => void;
}) {
  const id = useId();
  const [text, setText] = useState(value === undefined ? "" : String(value));

  useEffect(() => {
    setText(value === undefined ? "" : String(value));
  }, [value]);

  const commit = () => {
    const parsed = parseNumberInput(text);
    if (parsed.kind === "invalid") {
      setText(value === undefined ? "" : String(value));
      return;
    }
    if (parsed.kind === "clear") {
      setText("");
      onCommit(undefined);
      return;
    }
    setText(String(parsed.value));
    onCommit(parsed.value);
  };

  return (
    <Field>
      <FieldLabel htmlFor={id}>{field.label}</FieldLabel>
      <Input
        id={id}
        type="number"
        min={field.min}
        max={field.max}
        value={text}
        placeholder="默认"
        onChange={(event) => setText(event.target.value)}
        onBlur={commit}
        onKeyDown={(event) => {
          if (event.key === "Enter") event.currentTarget.blur();
        }}
        className="h-8 font-mono text-[12px]"
      />
      <FieldDescription>{field.hint}</FieldDescription>
    </Field>
  );
}

function PansouChannelsField({
  channels,
  onCommit,
}: {
  channels?: string[];
  onCommit: (next: string[]) => void;
}) {
  const id = useId();
  const joined = channelsToText(channels);
  const [text, setText] = useState(joined);

  // 依赖序列化后的字符串：父级每次渲染都会给出新数组，依赖数组会让输入框
  // 在打字过程中被重置。
  useEffect(() => {
    setText(joined);
  }, [joined]);

  return (
    <Field>
      <FieldLabel htmlFor={id}>TG 频道</FieldLabel>
      <Input
        id={id}
        value={text}
        placeholder="留空＝只用插件"
        onChange={(event) => setText(event.target.value)}
        onBlur={() => {
          const next = textToChannels(text);
          setText(channelsToText(next));
          onCommit(next);
        }}
        onKeyDown={(event) => {
          if (event.key === "Enter") event.currentTarget.blur();
        }}
        className="h-8 font-mono text-[12px]"
      />
      <FieldDescription>{EMBEDDED_CHANNELS_HINT}</FieldDescription>
    </Field>
  );
}

export function SourceSection() {
  const source = useSettingsSelector((value) => value.config.source);
  const updateSource = useSettingsSelector((value) => value.updateSource);
  const setConfig = useSettingsSelector((value) => value.setConfig);
  const searchBusy = useSettingsSelector(
    (value) => value.detection.searchBusy,
  );
  const searchNote = useSettingsSelector(
    (value) => value.detection.searchNote,
  );
  const runSearch = useSettingsSelector(
    (value) => value.detection.runSearch,
  );
  const pansouHealth = useSettingsSelector((value) => value.pansouHealth);
  const notify = useToast();
  const [testing, runTest] = useAsyncAction();
  const modeId = useId();
  const xiageba = source.xiageba ?? {
    enable: false,
    server: "https://so.liumingye.cn",
  };
  const [openSource, setOpenSource] = useState<SourceKey | null>(() => {
    if (source.cloudsaver.enable) return "cloudsaver";
    if (source.pansou.enable) return "pansou";
    if (xiageba.enable) return "xiageba";
    return "cloudsaver";
  });
  // mode/embedded 可能落在 source.pansou（今天）或 search.pansou（task-13 契约）：
  // readPansou 负责挑一处读，writePansou 写回同一处，老后端不会丢字段。
  const shelf = readPansou({ source });
  const mode = shelf.mode;
  const embedded: PansouEmbeddedConfig = shelf.embedded;
  const modeOption =
    PANSOU_MODE_OPTIONS.find((option) => option.value === mode) ??
    PANSOU_MODE_OPTIONS[0];
  const notices = pansouNotices(source.pansou.notices);
  const servers = source.pansou.servers ?? [];
  // 勾选清单：health 的 available_plugins 优先，读不到时退到本地已保存的白名单。
  const pluginsCatalog = pluginCatalog(pansouHealth.health?.embedded, embedded.plugins);

  const commitMode = (value: string) => {
    const next = PANSOU_MODE_OPTIONS.find((option) => option.value === value);
    setConfig((prev) => {
      const current = readPansou(prev);
      return writePansou(prev, {
        mode: next?.value ?? "auto",
        embedded: current.embedded,
      });
    });
  };

  const commitEmbedded = (key: EmbeddedNumberKey, value: number | undefined) => {
    setConfig((prev) => {
      const current = readPansou(prev);
      const next: PansouEmbeddedConfig = { ...current.embedded };
      if (value === undefined) delete next[key];
      else next[key] = value;
      return writePansou(prev, { mode: current.mode, embedded: next });
    });
  };

  const commitChannels = (next: string[]) => {
    setConfig((prev) => {
      const current = readPansou(prev);
      return writePansou(prev, {
        mode: current.mode,
        embedded: { ...current.embedded, channels: next },
      });
    });
  };

  /** undefined ＝全部勾上＝删键跟随默认。 */
  const commitPlugins = (next: string[] | undefined) => {
    setConfig((prev) => writePlugins(prev, next));
  };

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

  const toggleSource = (key: SourceKey) => {
    setOpenSource((current) => (current === key ? null : key));
  };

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
            disabled={searchBusy}
            onClick={() => void runSearch()}
          >
            {searchBusy ? (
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
      <div className="space-y-3">
        {searchNote ? (
          <div className="rounded-md bg-line-soft/50 px-3 py-2 text-[12px] text-muted-ink">
            {searchNote}
          </div>
        ) : null}
        <div className="divide-y divide-line/80 border-y border-line/80">
          <SourcePanel
            label="CloudSaver"
            description="需要服务器地址与账号；token 失效时自动重新登录。"
            icon={Cloud}
            enabled={source.cloudsaver.enable}
            open={openSource === "cloudsaver"}
            onToggle={() => toggleSource("cloudsaver")}
            onEnabledChange={(checked) =>
              updateSource("cloudsaver", "enable", checked)
            }
          >
            <div className="grid gap-2 md:grid-cols-2">
              <SourceTextField
                label="服务器"
                mono
                value={source.cloudsaver.server}
                onChange={(next) => updateSource("cloudsaver", "server", next)}
              />
              <SourceTextField
                label="用户名"
                value={source.cloudsaver.username}
                onChange={(next) => updateSource("cloudsaver", "username", next)}
              />
              <SourceTextField
                label="密码"
                secret
                value={source.cloudsaver.password}
                onChange={(next) => updateSource("cloudsaver", "password", next)}
              />
              <SourceTextField
                label="Token"
                secret
                value={source.cloudsaver.token}
                onChange={(next) => updateSource("cloudsaver", "token", next)}
              />
            </div>
          </SourcePanel>

          <SourcePanel
            label="PanSou"
            description="按关键词返回夸克网盘分享；内置模式省掉独立服务，远程模式沿用现有 HTTP 适配器。"
            icon={Radar}
            enabled={source.pansou.enable}
            open={openSource === "pansou"}
            onToggle={() => toggleSource("pansou")}
            onEnabledChange={(checked) =>
              updateSource("pansou", "enable", checked)
            }
          >
            <div className="grid gap-2 md:grid-cols-2">
              <SourceTextField
                label="服务器"
                mono
                value={source.pansou.server}
                onChange={(next) => updateSource("pansou", "server", next)}
              />
              <Field>
                <FieldLabel htmlFor={modeId}>运行模式</FieldLabel>
                <Select
                  value={mode}
                  items={PANSOU_MODE_OPTIONS}
                  onValueChange={commitMode}
                >
                  <SelectTrigger
                    id={modeId}
                    className="h-8"
                    aria-label="PanSou 运行模式"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {PANSOU_MODE_OPTIONS.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
            </div>
            <p className="mt-1 text-[12px] leading-4 text-muted-ink">
              {modeOption.hint}
            </p>

            {mode === "remote" ? (
              <div className="mt-2 rounded-md border border-line bg-line-soft/35 px-2.5 py-2">
                <div className="text-[12px] font-medium text-ink">远程实例</div>
                {servers.length > 0 ? (
                  <div className="mt-1 flex flex-wrap gap-1">
                    {servers.map((server) => (
                      <span
                        key={server}
                        className="rounded bg-panel px-1.5 py-0.5 font-mono text-[11px] text-muted-ink"
                      >
                        {server}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="mt-1 text-[12px] leading-4 text-muted-ink">
                    没有配置多实例：只使用上面的服务器地址。
                  </p>
                )}
                <p className="mt-1 text-[12px] leading-4 text-subtle">
                  只用这些远程实例，不会启用内置 pansou；按顺序尝试，服务器地址视为第一个实例。
                </p>
              </div>
            ) : (
              <div className="mt-2 space-y-2 rounded-md border border-line bg-panel/70 px-2.5 py-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-[12px] font-medium text-ink">内置参数</span>
                  <span className="text-[12px] text-subtle">留空＝用服务端默认档</span>
                </div>
                <p className="text-[12px] leading-4 text-warn">
                  {EMBEDDED_RESTART_HINT}
                </p>
                <div className="grid gap-2 sm:grid-cols-2">
                  {EMBEDDED_FIELDS.map((field) => (
                    <PansouNumberField
                      key={field.key}
                      field={field}
                      value={embedded[field.key]}
                      onCommit={(value) => commitEmbedded(field.key, value)}
                    />
                  ))}
                </div>
                <PansouChannelsField
                  channels={embedded.channels}
                  onCommit={commitChannels}
                />
                <PansouPluginsField
                  catalog={pluginsCatalog}
                  configured={embedded.plugins}
                  missing={pansouHealth.health?.embedded?.missing}
                  onCommit={commitPlugins}
                />
              </div>
            )}

            {notices.length > 0 ? (
              <div className="mt-2 space-y-1 rounded-md border border-line bg-panel/70 px-2.5 py-1.5 text-[12px] text-muted-ink">
                {notices.map((notice, index) => (
                  <div key={`${index}-${notice}`}>{notice}</div>
                ))}
              </div>
            ) : null}
          </SourcePanel>

          <SourcePanel
            label="下歌吧"
            description="第三方网盘资源搜索引擎；默认关闭，启用后参与盘搜聚合。"
            icon={Globe2}
            enabled={xiageba.enable}
            open={openSource === "xiageba"}
            onToggle={() => toggleSource("xiageba")}
            onEnabledChange={(checked) =>
              updateSource("xiageba", "enable", checked)
            }
          >
            <SourceTextField
              label="站点地址"
              mono
              value={xiageba.server}
              onChange={(next) => updateSource("xiageba", "server", next)}
            />
            <div className="mt-3 rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-[12px] leading-5 text-warn">
              搜索约 30 次/分钟、获取链接约 15 次/分钟；仅建议个人低频使用，关键词会发送给该第三方站点。
            </div>
            <p className="mt-2 text-[12px] leading-4 text-muted-ink">
              搜索结果先显示候选，点击复制、探查、校验或新建任务时才会换取真实链接。七种网盘均可搜索与复制，任务操作仅开放夸克。
            </p>
          </SourcePanel>
        </div>
      </div>
    </PageSection>
  );
}
