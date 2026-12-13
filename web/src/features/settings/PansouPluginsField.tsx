import { useId } from "react";
import { cn } from "../../lib/utils";
import { AlertStrip } from "../../components/AlertStrip";
import {
  LAST_PLUGIN_HINT,
  readPluginPick,
  togglePlugin,
  type PluginCatalog,
} from "./pansouConfig";
import { missingPluginsNotice } from "./pansouHealth";

/** 清单退化时说明来源，别让用户以为这就是全部。 */
const catalogNotes: Record<PluginCatalog["source"], string | null> = {
  available: null,
  whitelist: "清单来自当前白名单（服务端还没返回完整插件列表），可能不是全部插件。",
  plugins: "清单来自本次生效的插件（服务端还没返回完整插件列表），可能不是全部插件。",
  config: "服务端状态暂时读不到，清单用的是已保存的白名单，可能不完整。",
  none: null,
};

export type PansouPluginsFieldProps = {
  /** 候选清单（由 `pluginCatalog()` 算出，已经带了来源与完整性）。 */
  catalog: PluginCatalog;
  /** 配置里的白名单；缺键/空数组＝全部启用。 */
  configured?: string[];
  /** health 的 missing：配置了但没编译进来。 */
  missing?: string[];
  onCommit: (plugins: string[] | undefined) => void;
};

/**
 * 「启用的插件」勾选列表。
 * - 白名单为空（缺键/[]）＝全部启用，所以全部勾上；
 * - 取消任意一个 → 保存勾选集合；全部重新勾上 → 删键（跟随默认）；
 * - 最后一个不许取消：空数组语义是"全部"，表达不了"零个"。
 */
export function PansouPluginsField({
  catalog,
  configured,
  missing,
  onCommit,
}: PansouPluginsFieldProps) {
  const hintId = useId();
  const pick = readPluginPick(catalog.names, configured);
  const missingNotice = missingPluginsNotice({ missing });
  const catalogNote = catalogNotes[catalog.source];

  if (pick.catalog.length === 0) {
    return (
      <div className="border-t border-line pt-2">
        <div className="text-[12px] font-medium text-ink">启用的插件</div>
        <p className="mt-1 text-[12px] leading-4 text-muted-ink">
          读不到插件清单（服务端没有返回可启用的插件列表），这里暂时不能勾选。内置 PanSou 状态能读到后会自动列出；其它参数照常可以改。
        </p>
        {missingNotice ? (
          <p className="mt-1 text-[12px] leading-4 text-warn">{missingNotice}</p>
        ) : null}
      </div>
    );
  }

  const onlyOne = pick.selected.length <= 1;

  return (
    <div className="border-t border-line pt-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[12px] font-medium text-ink">启用的插件</span>
        <span className="font-mono text-[11px] text-subtle">
          已选 {pick.selected.length} / {pick.catalog.length}
          {pick.followingDefault ? "（跟随默认）" : ""}
        </span>
      </div>
      <p id={hintId} className="mt-1 text-[12px] leading-4 text-muted-ink">
        全部勾上＝跟随默认（保存时删掉这个键，以后编译进新插件会自动启用）；取消勾选会写入
        `embedded.plugins`。改完同样需要重启服务端。
      </p>
      <div className="mt-2 grid gap-1 sm:grid-cols-2 lg:grid-cols-3">
        {pick.catalog.map((name) => {
          const checked = pick.selected.includes(name);
          // 只剩这一个时锁住：取消它就等于"一个都不启用"，配置表达不了。
          const locked = checked && onlyOne;
          return (
            <label
              key={name}
              className={cn(
                "flex min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-[12px]",
                locked ? "text-subtle" : "text-ink",
                "hover:bg-line-soft/70",
              )}
            >
              <input
                type="checkbox"
                checked={checked}
                disabled={locked}
                data-plugin={name}
                data-state={checked ? "on" : "off"}
                data-locked={locked ? "true" : undefined}
                aria-describedby={locked ? hintId : undefined}
                onChange={() => {
                  const next = togglePlugin(pick.catalog, configured, name);
                  if (next.kind === "hold") return;
                  onCommit(next.plugins);
                }}
                className="size-3.5 shrink-0 accent-[var(--brand)] disabled:cursor-not-allowed disabled:opacity-60"
              />
              <span className="min-w-0 truncate font-mono">{name}</span>
            </label>
          );
        })}
      </div>
      {onlyOne ? (
        <p className="mt-1 text-[12px] leading-4 text-warn">{LAST_PLUGIN_HINT}</p>
      ) : null}
      {catalogNote ? (
        <p className="mt-1 text-[12px] leading-4 text-subtle">{catalogNote}</p>
      ) : null}
      {pick.preserved.length > 0 ? (
        <p className="mt-1 text-[12px] leading-4 text-subtle">
          配置里还有不在清单内的名字：{pick.preserved.join(", ")}
          （选一部分时原样保留；全部勾上会随"跟随默认"一起清掉）。
        </p>
      ) : null}
      {missingNotice ? (
        <AlertStrip
          tone="warn"
          title="有插件没编进当前二进制"
          description={missingNotice}
          className="mt-2"
        />
      ) : null}
    </div>
  );
}
