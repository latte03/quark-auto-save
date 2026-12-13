import { useCallback, useEffect, useRef, useState } from "react";
import { Loader2, RefreshCw, ServerCog } from "lucide-react";
import {
  getPansouHealth,
  PansouHealthUnavailable,
  type PansouHealth,
} from "../../lib/api";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { AlertStrip } from "../../components/AlertStrip";
import { PageSection } from "../../components/PageSection";
import {
  authLabel,
  batchTimeoutText,
  cacheMaxText,
  failedNotice,
  healthWarnings,
  isEmptyHealth,
  isEmbeddedReady,
  modeLabel,
  outboundText,
  pluginCountText,
  pluginNames,
  proxySourceNotice,
  proxySourceText,
  remoteNotice,
  secondsText,
} from "./pansouHealth";
import { useSettings } from "./SettingsContext";

const readyLabels = {
  true: { text: "就绪", variant: "ok" as const },
  false: { text: "未就绪", variant: "warn" as const },
  unknown: { text: "未知", variant: "neutral" as const },
};

function Row({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-baseline gap-2 py-0.5">
      <span className="w-[92px] shrink-0 text-[12px] text-muted-ink">{label}</span>
      <span className="min-w-0 flex-1 break-all font-mono text-[12px] text-ink">
        {value}
      </span>
    </div>
  );
}

export type PansouHealthPanelProps = {
  health: PansouHealth | null;
  loading: boolean;
  error: string;
  unavailable: boolean;
};

/** 纯展示：数据由外面取，测试可以直接喂各种状态。 */
export function PansouHealthPanel({
  health,
  loading,
  error,
  unavailable,
}: PansouHealthPanelProps) {
  if (unavailable) {
    return (
      <p className="rounded-md bg-line-soft/50 px-3 py-2 text-[12px] leading-5 text-muted-ink">
        服务端暂未提供内置 PanSou 状态接口（`/api/pansou/health`）。内置接线落地后这里会自动显示状态，不需要改配置。
      </p>
    );
  }
  if (error) {
    return (
      <AlertStrip
        tone="danger"
        title="读取内置 PanSou 状态失败"
        description={error}
      />
    );
  }
  if (!health) {
    return (
      <p className="px-1 py-1.5 text-[12px] text-subtle">
        {loading ? "正在读取内置 PanSou 状态…" : "还没有读到状态。"}
      </p>
    );
  }
  if (isEmptyHealth(health)) {
    return (
      <p className="rounded-md bg-line-soft/50 px-3 py-2 text-[12px] leading-5 text-muted-ink">
        服务端返回了空状态：这个版本可能还没内置 PanSou，或接口只在内置模式下返回内容。
      </p>
    );
  }

  const embedded = health.embedded;
  const ready = isEmbeddedReady(embedded);
  const readyLabel =
    ready === true
      ? readyLabels.true
      : ready === false
        ? readyLabels.false
        : readyLabels.unknown;
  const proxyNotice = proxySourceNotice(embedded?.proxy_source);
  // 显式内置失败时，即使服务端顺手带了 remote 段，也绝不提示"远程可用"。
  const failed = failedNotice(health);
  const remote = failed ? null : remoteNotice(health.remote);
  const names = pluginNames(embedded);
  const whitelist = embedded?.whitelist ?? [];
  const missing = embedded?.missing ?? [];
  const channels = embedded?.channels ?? [];
  const proxy = proxySourceText(embedded?.proxy_source, embedded?.proxy_url);
  const auth = authLabel(health);
  const warnings = healthWarnings(health);
  const background =
    embedded?.background_workers !== undefined || embedded?.background_tasks !== undefined
      ? `${embedded?.background_workers ?? "?"} 线程 / ${embedded?.background_tasks ?? "?"} 队列`
      : null;

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant="info">模式 {modeLabel(health.mode)}</Badge>
        {health.effective_mode && health.effective_mode !== health.mode ? (
          <Badge variant={failed ? "danger" : "neutral"}>
            实际 {modeLabel(health.effective_mode)}
          </Badge>
        ) : null}
        {embedded ? (
          <>
            <Badge variant={failed ? "danger" : readyLabel.variant}>
              内置实例{failed ? "失败" : readyLabel.text}
            </Badge>
            <span className="font-mono text-[12px] text-subtle">
              插件 {pluginCountText(embedded)}
            </span>
            {outboundText(embedded) ? (
              <span className="font-mono text-[12px] text-subtle">
                出口并发 {outboundText(embedded)}
              </span>
            ) : null}
            {cacheMaxText(embedded) ? (
              <span className="font-mono text-[12px] text-subtle">
                缓存上限 {cacheMaxText(embedded)}
              </span>
            ) : null}
          </>
        ) : null}
        {loading ? (
          <span className="ml-auto font-mono text-[12px] text-subtle">读取中…</span>
        ) : null}
      </div>

      {/* 代理来源 = env 是真风险：补丁可能被上游升级冲掉，必须显眼。 */}
      {proxyNotice ? (
        <AlertStrip
          tone={proxyNotice.tone === "danger" ? "danger" : "warn"}
          title={proxyNotice.title}
          description={proxyNotice.description}
        />
      ) : null}

      {failed ? (
        <AlertStrip
          tone="danger"
          title={failed.title}
          description={failed.description}
        />
      ) : health.embedded_error ? (
        <AlertStrip
          tone="danger"
          title="内置 pansou 初始化失败"
          description={health.embedded_error}
        />
      ) : null}

      {warnings.map((warning) => (
        <AlertStrip key={warning} tone="warn" title={warning} />
      ))}

      {remote ? (
        <AlertStrip
          tone={remote.tone}
          title={remote.title}
          description={remote.description}
        />
      ) : null}

      {health.message ? (
        <p className="rounded-md bg-line-soft/50 px-3 py-2 text-[12px] leading-5 text-muted-ink">
          {health.message}
        </p>
      ) : null}

      <div className="rounded-md bg-line-soft/40 px-3 py-2">
        {embedded?.cache_path ? (
          <Row label="缓存路径" value={embedded.cache_path} />
        ) : null}
        {names.length > 0 ? (
          <Row label="已注册插件" value={names.join(", ")} />
        ) : null}
        {whitelist.length > 0 ? (
          <Row label="插件白名单" value={whitelist.join(", ")} />
        ) : null}
        {missing.length > 0 ? (
          <Row label="未注册" value={`${missing.join(", ")}（这次编译没导入）`} />
        ) : null}
        {embedded ? (
          <Row
            label="TG 频道"
            value={channels.length > 0 ? channels.join(", ") : "只用插件，不打 t.me"}
          />
        ) : null}
        {background ? <Row label="后台补跑" value={background} /> : null}
        {batchTimeoutText(embedded) ? (
          <Row label="单次批超时" value={batchTimeoutText(embedded) ?? ""} />
        ) : null}
        {secondsText(embedded?.plugin_timeout_seconds) ? (
          <Row
            label="单插件超时"
            value={secondsText(embedded?.plugin_timeout_seconds) ?? ""}
          />
        ) : null}
        {secondsText(embedded?.async_response_timeout_seconds) ? (
          <Row
            label="异步窗口"
            value={secondsText(embedded?.async_response_timeout_seconds) ?? ""}
          />
        ) : null}
        {proxy ? <Row label="出口代理" value={proxy} /> : null}
        {auth ? <Row label="自带认证" value={auth} /> : null}
        {!failed && (health.remote?.server ?? health.remote?.servers?.[0]) ? (
          <Row
            label="远程实例"
            value={[health.remote?.server, ...(health.remote?.servers ?? [])]
              .filter(Boolean)
              .filter((item, index, all) => all.indexOf(item) === index)
              .join(", ")}
          />
        ) : null}
        {!failed && typeof health.remote?.status === "number" ? (
          <Row
            label="上游状态"
            value={`HTTP ${health.remote.status}${
              health.remote.upstream_status
                ? ` · ${health.remote.upstream_status}`
                : ""
            }`}
          />
        ) : null}
        {!failed && !embedded && !health.remote && !health.message ? (
          <p className="text-[12px] text-subtle">
            服务端只返回了模式，没有更多状态可展示。
          </p>
        ) : null}
      </div>
    </div>
  );
}

/**
 * 设置页里的「内置 PanSou 状态」：PanSou 没启用时连请求都不发；启用后取一次
 * health，之后靠手动「刷新」。后端没落地时按"接口未提供"降级，不报错。
 */
export function PansouHealthSection() {
  const { config } = useSettings();
  const enabled = config.source.pansou.enable;
  const [health, setHealth] = useState<PansouHealth | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [unavailable, setUnavailable] = useState(false);
  const seq = useRef(0);

  const load = useCallback(async () => {
    const current = (seq.current += 1);
    setLoading(true);
    setError("");
    try {
      const result = await getPansouHealth();
      if (seq.current !== current) return;
      setHealth(result);
      setUnavailable(false);
    } catch (cause) {
      if (seq.current !== current) return;
      if (cause instanceof PansouHealthUnavailable) {
        setHealth(null);
        setUnavailable(true);
      } else {
        setError(cause instanceof Error ? cause.message : "读取失败");
      }
    } finally {
      if (seq.current === current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!enabled) return;
    void load();
    return () => {
      // 卸载后仍在飞的请求不再落状态。
      seq.current += 1;
    };
  }, [enabled, load]);

  return (
    <PageSection
      id="settings-pansou"
      title="内置 PanSou 状态"
      description="内置模式下 pansou 跑在 QAS 进程里；这里显示它是否就绪、插件与出口配置。"
      action={
        <Button
          variant="secondary"
          size="sm"
          disabled={!enabled || loading}
          onClick={() => void load()}
        >
          {loading ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
          ) : (
            <RefreshCw className="h-3.5 w-3.5" />
          )}
          刷新
        </Button>
      }
    >
      {enabled ? (
        <PansouHealthPanel
          health={health}
          loading={loading}
          error={error}
          unavailable={unavailable}
        />
      ) : (
        <div className="flex items-start gap-2.5">
          <ServerCog className="mt-0.5 h-4 w-4 shrink-0 text-subtle" />
          <p className="min-w-0 flex-1 text-[12px] leading-5 text-muted-ink">
            PanSou 未启用：到上面「搜索源」打开 PanSou 后，这里会显示内置实例的状态（未启用时不会请求后端）。
          </p>
        </div>
      )}
    </PageSection>
  );
}
