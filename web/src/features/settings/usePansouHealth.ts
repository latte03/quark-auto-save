import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  getPansouHealth,
  PansouHealthUnavailable,
  type PansouHealth,
} from "../../lib/api";

export type PansouHealthState = {
  health: PansouHealth | null;
  loading: boolean;
  error: string;
  /** 服务端还没提供 `/api/pansou/health`：按"未提供"降级，不报错。 */
  unavailable: boolean;
  reload: () => void;
};

/**
 * 内置 PanSou 状态：PanSou 没启用时连请求都不发；启用后取一次，之后靠手动 reload。
 * 放在 SettingsProvider 里跑一次，设置页的勾选列表与状态面板共用同一份状态，
 * 免得同一屏发两次同样的请求。
 */
export function usePansouHealth(enabled: boolean): PansouHealthState {
  const [health, setHealth] = useState<PansouHealth | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [unavailable, setUnavailable] = useState(false);
  const seq = useRef(0);

  const reload = useCallback(async () => {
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
    void reload();
    return () => {
      // 卸载后仍在飞的请求不再落状态。
      seq.current += 1;
    };
  }, [enabled, reload]);

  // 给按钮用的同步版本，保持引用稳定（否则 context value 每次都变）。
  const reloadSync = useCallback(() => {
    void reload();
  }, [reload]);

  return useMemo(
    () => ({ health, loading, error, unavailable, reload: reloadSync }),
    [health, loading, error, unavailable, reloadSync],
  );
}
