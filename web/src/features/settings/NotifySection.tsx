import { useState } from "react";
import { Bell, Check, Loader2, Plus, Trash2 } from "lucide-react";
import { testNotify } from "../../lib/api";
import { cn } from "../../lib/utils";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../../components/ui/select";
import { PageSection } from "../../components/PageSection";
import { useToast } from "../../components/ToastProvider";
import { isSecret, pushLabels } from "./constants";
import {
  applyEvents,
  applyDigestInterval,
  canUncheckEvent,
  channelEntries,
  DIGEST_INTERVAL_KEY,
  DIGEST_INTERVALS,
  EVENTS_KEY,
  NOTIFY_EVENTS,
  selectedDigestInterval,
  selectedEvents,
} from "./notifyEvents";
import { useAsyncAction } from "./useAsyncAction";
import { useSettingsSelector } from "./SettingsContext";

export function NotifySection() {
  const pushConfig = useSettingsSelector(
    (value) => value.config.push_config,
  );
  const setConfig = useSettingsSelector((value) => value.setConfig);
  const notify = useToast();
  const [newChannel, setNewChannel] = useState("");
  const [testing, runTest] = useAsyncAction();
  const [notifyLog, setNotifyLog] = useState("");
  // events 不是推送渠道：渠道列表单独算，事件订阅单独一块控件。
  const channels = channelEntries(pushConfig);
  const events = selectedEvents(pushConfig[EVENTS_KEY]);
  const digestInterval = selectedDigestInterval(
    pushConfig[DIGEST_INTERVAL_KEY],
  );
  const allEventsOn = events.length === NOTIFY_EVENTS.length;

  const toggleEvent = (key: string) => {
    const next = events.includes(key)
      ? events.filter((item) => item !== key)
      : [...events, key];
    if (next.length === 0) return;
    setConfig((prev) => ({
      ...prev,
      push_config: applyEvents(prev.push_config, next),
    }));
  };

  const handleTest = () =>
    runTest(async () => {
      try {
        const result = await testNotify();
        const failed = result.channels.filter((item) => !item.ok);
        const ok = result.channels.length - failed.length;
        notify(
          `推送测试：${ok}/${result.channels.length} 成功${
            failed.length > 0
              ? `，${failed.map((item) => item.channel).join("、")} 失败`
              : ""
          }`,
          failed.length > 0 ? "warn" : "ok",
        );
        setNotifyLog(result.log.trim());
      } catch (cause) {
        notify(cause instanceof Error ? cause.message : "推送测试失败", "error");
      }
    });

  return (
    <PageSection
      id="settings-notify"
      className="overflow-visible"
      title="通知"
      description="故障首次出现时实时提醒；转存、下载和签到成功按周期汇总，无变化不推送。"
      action={
        <Button
          variant="secondary"
          size="sm"
          disabled={testing || channels.length === 0}
          onClick={() => void handleTest()}
        >
          {testing ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
          ) : (
            <Bell className="h-3.5 w-3.5" />
          )}
          发送测试
        </Button>
      }
    >
      {/* 事件订阅：与渠道列表平级但独立的一块，全选＝跟随默认（不写死名单）。 */}
      <div className="mb-2 rounded-md bg-line-soft/50 p-2.5">
        <div className="mb-2 flex flex-wrap items-center gap-2 border-b border-line/60 pb-2">
          <span className="text-[12px] font-medium text-ink">成功摘要</span>
          <span className="text-[12px] text-subtle">
            合并该时间桶内的成功结果；空周期不发送
          </span>
          <Select
            value={digestInterval}
            items={DIGEST_INTERVALS.map((option) => ({ ...option }))}
            onValueChange={(value) =>
              setConfig((prev) => ({
                ...prev,
                push_config: applyDigestInterval(prev.push_config, value),
              }))
            }
          >
            <SelectTrigger
              className="ml-auto h-7 w-[132px] text-[12px]"
              aria-label="成功摘要间隔"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {DIGEST_INTERVALS.map((option) => (
                <SelectItem key={option.value} value={option.value}>
                  {option.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-[12px] font-medium text-ink">事件</span>
          <span className="text-[12px] text-subtle">
            故障首次出现或原因变化时实时提醒
          </span>
          {allEventsOn ? (
            <span className="ml-auto font-mono text-[11px] text-subtle">
              跟随默认
            </span>
          ) : null}
        </div>
        <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
          {NOTIFY_EVENTS.map((option) => {
            const active = events.includes(option.value);
            const locked = !canUncheckEvent(events, option.value);
            return (
              <button
                key={option.value}
                type="button"
                aria-pressed={active}
                disabled={locked}
                title={
                  locked
                    ? "至少要留一项：空名单在服务端等于「全开」"
                    : `${option.value}`
                }
                onClick={() => toggleEvent(option.value)}
                className={cn(
                  "flex h-7 items-center gap-1 rounded-md px-2 text-[12px] transition-[background-color,color] duration-150 ease-out",
                  active
                    ? "bg-brand-soft font-medium text-brand-ink"
                    : "text-muted-ink hover:bg-line-soft hover:text-ink",
                  locked && "cursor-not-allowed opacity-60",
                )}
              >
                {active ? <Check className="h-3 w-3" /> : null}
                {option.label}
              </button>
            );
          })}
        </div>
        <p className="mt-1.5 text-[12px] leading-4 text-muted-ink">
          全选表示「跟随默认」：保存时不会写死事件名单，以后后端新增的事件会自动订阅。
          至少要留一项——空名单在服务端等于全开。同一故障持续期间不重复提醒，恢复后记入成功摘要。
        </p>
      </div>

      {channels.length > 0 ? (
        <div className="space-y-1 rounded-md bg-line-soft/50 p-2">
          {channels.map(([key, value]) => (
            <div key={key} className="flex items-center gap-3 px-1.5 py-1.5">
              <span className="w-[132px] shrink-0 text-[12px] font-medium text-ink">
                {pushLabels[key] ?? key}
              </span>
              <span className="font-mono text-[12px] uppercase tracking-[0.08em] text-subtle">
                {key}
              </span>
              <Input
                value={String(value)}
                onChange={(event) =>
                  setConfig((prev) => ({
                    ...prev,
                    push_config: { ...prev.push_config, [key]: event.target.value },
                  }))
                }
                type={isSecret(key) ? "password" : "text"}
                className="ml-auto h-7 max-w-[320px] font-mono text-[12px]"
                aria-label={pushLabels[key] ?? key}
              />
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={`删除 ${key}`}
                onClick={() =>
                  setConfig((prev) => {
                    const next = { ...prev.push_config };
                    delete next[key];
                    return { ...prev, push_config: next };
                  })
                }
              >
                <Trash2 className="h-3.5 w-3.5" />
              </Button>
            </div>
          ))}
        </div>
      ) : (
        <p className="text-[12px] text-muted-ink">
          还没有添加通知渠道；从下面选择一项后填写参数。
        </p>
      )}
      <div className="mt-2 flex gap-2">
        <Select
          value={newChannel || "__none__"}
          items={[
            { value: "__none__", label: "添加通知渠道…" },
            ...Object.keys(pushLabels)
              .filter((key) => !(key in pushConfig))
              .map((key) => ({ value: key, label: pushLabels[key] ?? key })),
          ]}
          onValueChange={(value) =>
            setNewChannel(!value || value === "__none__" ? "" : value)
          }
        >
          <SelectTrigger className="max-w-[240px]" aria-label="选择要添加的通知渠道">
            <SelectValue placeholder="添加通知渠道…" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="__none__">添加通知渠道…</SelectItem>
            {Object.keys(pushLabels)
              .filter((key) => !(key in pushConfig))
              .map((key) => (
                <SelectItem key={key} value={key}>
                  {pushLabels[key]}
                </SelectItem>
              ))}
          </SelectContent>
        </Select>
        <Button
          variant="secondary"
          size="sm"
          disabled={!newChannel}
          onClick={() => {
            if (!newChannel) return;
            setConfig((prev) => ({
              ...prev,
              push_config: { ...prev.push_config, [newChannel]: "" },
            }));
            setNewChannel("");
            notify("已添加通知渠道，填写后保存", "ok");
          }}
        >
          <Plus className="h-3.5 w-3.5" />
          添加
        </Button>
      </div>
      {notifyLog ? (
        <pre className="mt-2 max-h-48 overflow-auto whitespace-pre-wrap rounded-md bg-line-soft/50 p-2.5 font-mono text-[12px] leading-relaxed text-muted-ink">
          {notifyLog}
        </pre>
      ) : null}
    </PageSection>
  );
}
