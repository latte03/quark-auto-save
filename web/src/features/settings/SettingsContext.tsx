import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
  type ReactNode,
  type SetStateAction,
} from "react";
import type { AppConfig, PluginConfig } from "../../lib/types";
import type { ThemeMode } from "../../lib/theme";
import { usePansouHealth, type PansouHealthState } from "./usePansouHealth";
import { useSourceDetection, type Detection } from "./useSourceDetection";

export type SettingsContextValue = {
  config: AppConfig;
  setConfig: (updater: SetStateAction<AppConfig>) => void;
  update: <K extends keyof AppConfig>(key: K, value: AppConfig[K]) => void;
  updatePlugin: (
    plugin: string,
    key: string,
    value: PluginConfig[string],
  ) => void;
  updateSource: (
    source: "cloudsaver" | "xiageba" | "pansou",
    key: string,
    value: string | boolean,
  ) => void;
  updateLocalDownload: (
    key: keyof AppConfig["local_download"],
    value: string | number | boolean,
  ) => void;
  updateMagic: (
    id: string,
    field: "name" | "pattern" | "replace",
    value: string,
  ) => void;
  pluginStatus: Record<string, boolean>;
  running: boolean;
  theme: ThemeMode;
  onThemeChange: (mode: ThemeMode) => void;
  onAdoptDefaults: () => void;
  onAdoptPatch: (patch: Partial<AppConfig>) => void;
  onSign: () => void;
  onTasksReload: () => void;
  detection: Detection;
  /** 内置 PanSou 状态：搜索源的插件勾选与状态面板共用这一次请求。 */
  pansouHealth: PansouHealthState;
};

type Listener = () => void;

type SettingsStore = {
  current: SettingsContextValue;
  subscribe: (listener: Listener) => () => void;
  getSnapshot: () => SettingsContextValue;
  emit: () => void;
};

const useIsomorphicLayoutEffect =
  typeof window === "undefined" ? useEffect : useLayoutEffect;

function createSettingsStore(initial: SettingsContextValue): SettingsStore {
  const listeners = new Set<Listener>();
  const store: SettingsStore = {
    current: initial,
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getSnapshot() {
      return store.current;
    },
    emit() {
      for (const listener of listeners) listener();
    },
  };
  return store;
}

/** 对外只暴露稳定 store；订阅者按切片比较，整份 config 变化不再惊动所有分区。 */
const SettingsStoreContext = createContext<SettingsStore | null>(null);

function useSettingsStore() {
  const store = useContext(SettingsStoreContext);
  if (!store) {
    throw new Error("useSettings must be used inside SettingsProvider");
  }
  return store;
}

/** 事件回调身份稳定，实际执行始终调用最新 props，避免父级重渲染把动作换新。 */
function useStableCallback<Args extends unknown[], Result>(
  callback: (...args: Args) => Result,
): (...args: Args) => Result {
  const ref = useRef(callback);
  ref.current = callback;
  return useCallback((...args: Args) => ref.current(...args), []);
}

export type SettingsProviderProps = {
  config: AppConfig;
  setConfig: (updater: SetStateAction<AppConfig>) => void;
  pluginStatus: Record<string, boolean>;
  running: boolean;
  theme: ThemeMode;
  onThemeChange: (mode: ThemeMode) => void;
  onAdoptDefaults: () => void;
  onAdoptPatch: (patch: Partial<AppConfig>) => void;
  onSign: () => void;
  onTasksReload: () => void;
  children: ReactNode;
};

export function SettingsProvider({
  config,
  setConfig,
  pluginStatus,
  running,
  theme,
  onThemeChange,
  onAdoptDefaults,
  onAdoptPatch,
  onSign,
  onTasksReload,
  children,
}: SettingsProviderProps) {
  const setConfigStable = useStableCallback(setConfig);
  const onThemeChangeStable = useStableCallback(onThemeChange);
  const onAdoptDefaultsStable = useStableCallback(onAdoptDefaults);
  const onAdoptPatchStable = useStableCallback(onAdoptPatch);
  const onSignStable = useStableCallback(onSign);
  const onTasksReloadStable = useStableCallback(onTasksReload);

  const update = useCallback(
    <K extends keyof AppConfig,>(key: K, value: AppConfig[K]) =>
      setConfigStable((prev) => ({ ...prev, [key]: value })),
    [setConfigStable],
  );

  const updatePlugin = useCallback(
    (plugin: string, key: string, value: PluginConfig[string]) =>
      setConfigStable((prev) => ({
        ...prev,
        plugins: {
          ...prev.plugins,
          [plugin]: { ...prev.plugins[plugin], [key]: value },
        },
      })),
    [setConfigStable],
  );

  const updateLocalDownload = useCallback(
    (key: keyof AppConfig["local_download"], value: string | number | boolean) =>
      setConfigStable((prev) => ({
        ...prev,
        local_download: { ...prev.local_download, [key]: value },
      })),
    [setConfigStable],
  );

  const updateSource = useCallback(
    (
      source: "cloudsaver" | "xiageba" | "pansou",
      key: string,
      value: string | boolean,
    ) =>
      setConfigStable((prev) => ({
        ...prev,
        source: {
          ...prev.source,
          [source]: { ...prev.source[source], [key]: value },
        },
      })),
    [setConfigStable],
  );

  const updateMagic = useCallback(
    (id: string, field: "name" | "pattern" | "replace", value: string) =>
      setConfigStable((prev) => ({
        ...prev,
        magic_regex: prev.magic_regex.map((rule) =>
          rule.id === id ? { ...rule, [field]: value } : rule,
        ),
      })),
    [setConfigStable],
  );

  const detection = useSourceDetection({
    config,
    setConfig: setConfigStable,
    updateSource,
    onAdoptDefaults: onAdoptDefaultsStable,
  });
  const pansouHealth = usePansouHealth(config.source.pansou.enable);

  const value = useMemo<SettingsContextValue>(
    () => ({
      config,
      setConfig: setConfigStable,
      update,
      updatePlugin,
      updateSource,
      updateLocalDownload,
      updateMagic,
      pluginStatus,
      running,
      theme,
      onThemeChange: onThemeChangeStable,
      onAdoptDefaults: onAdoptDefaultsStable,
      onAdoptPatch: onAdoptPatchStable,
      onSign: onSignStable,
      onTasksReload: onTasksReloadStable,
      detection,
      pansouHealth,
    }),
    [
      config,
      setConfigStable,
      update,
      updatePlugin,
      updateSource,
      updateLocalDownload,
      updateMagic,
      pluginStatus,
      running,
      theme,
      onThemeChangeStable,
      onAdoptDefaultsStable,
      onAdoptPatchStable,
      onSignStable,
      onTasksReloadStable,
      detection,
      pansouHealth,
    ],
  );

  const storeRef = useRef<SettingsStore | null>(null);
  if (!storeRef.current) storeRef.current = createSettingsStore(value);
  else storeRef.current.current = value;
  const store = storeRef.current;

  // render 期同步改写 snapshot，commit 后通知订阅者按各自切片比较是否重渲染。
  useIsomorphicLayoutEffect(() => {
    store.emit();
  }, [store, value]);

  return (
    <SettingsStoreContext.Provider value={store}>
      {children}
    </SettingsStoreContext.Provider>
  );
}

/** 粗粒度兼容入口；新增/迁移中的分区优先用 selector，只订阅自己用到的切片。 */
export function useSettings() {
  const store = useSettingsStore();
  return useSyncExternalStore(
    store.subscribe,
    store.getSnapshot,
    store.getSnapshot,
  );
}

/**
 * selector 必须返回已有引用或原始值（如 config.cookie、config.source、动作回调）；
 * 这样未改动的字段保持 Object.is 相等，不会把无关分区一起重渲染。
 */
export function useSettingsSelector<T>(
  selector: (value: SettingsContextValue) => T,
): T {
  const store = useSettingsStore();
  const getSelected = () => selector(store.getSnapshot());
  return useSyncExternalStore(store.subscribe, getSelected, getSelected);
}
