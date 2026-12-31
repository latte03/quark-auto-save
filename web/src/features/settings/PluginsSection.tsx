import { useState } from "react";
import { Loader2, Plug, Radar } from "lucide-react";
import { pluginDescriptions, pluginLabels } from "../../lib/mock";
import type { PluginConfig } from "../../lib/types";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { SwitchField } from "../../components/SwitchField";
import { PluginNumberField, PluginTextField } from "../../components/PluginField";
import { PageSection } from "../../components/PageSection";
import { isSecret, pluginFieldLabels } from "./constants";
import { SettingsAccordion } from "./SettingsAccordion";
import { useSettingsSelector } from "./SettingsContext";

function fieldLabel(key: string) {
  return pluginFieldLabels[key] ?? key;
}

function PluginFields({
  plugin,
  values,
  onChange,
}: {
  plugin: string;
  values: PluginConfig;
  onChange: (key: string, value: string | number | boolean) => void;
}) {
  return (
    <div className="grid gap-x-3 md:grid-cols-2">
      {Object.entries(values).map(([key, value]) => {
        const label = fieldLabel(key);
        if (typeof value === "boolean") {
          return (
            <div key={key} className="md:col-span-1">
              <SwitchField
                label={label}
                checked={value}
                onCheckedChange={(checked) => onChange(key, checked)}
              />
            </div>
          );
        }
        if (typeof value === "number") {
          return (
            <PluginNumberField
              key={key}
              label={label}
              value={value}
              onChange={(next) => onChange(key, next)}
            />
          );
        }
        return (
          <PluginTextField
            key={key}
            label={label}
            secret={isSecret(key)}
            placeholder={isSecret(key) ? "已配置，修改后保存" : `${plugin} ${key}`}
            value={value}
            onChange={(next) => onChange(key, next)}
          />
        );
      })}
    </div>
  );
}

export function PluginsSection() {
  const plugins = useSettingsSelector((value) => value.config.plugins);
  const updatePlugin = useSettingsSelector((value) => value.updatePlugin);
  const pluginStatus = useSettingsSelector((value) => value.pluginStatus);
  const alistBusy = useSettingsSelector(
    (value) => value.detection.alistBusy,
  );
  const alistNote = useSettingsSelector(
    (value) => value.detection.alistNote,
  );
  const runAlist = useSettingsSelector(
    (value) => value.detection.runAlist,
  );
  const [openPlugin, setOpenPlugin] = useState<string | null>(
    Object.keys(plugins)[0] ?? null,
  );

  const pluginNames = Object.keys(plugins);
  const activePlugins = pluginNames.filter((plugin) => pluginStatus[plugin]).length;

  return (
    <PageSection
      id="settings-plugins"
      title="插件"
      description="按固定顺序在转存后运行；PLUGIN_FLAGS 环境变量可在启动时排除插件。"
      action={
        <div className="flex items-center gap-2">
          <Badge variant="ok" dot>
            已连接 {activePlugins} / {pluginNames.length}
          </Badge>
          <Button
            variant="ghost"
            size="sm"
            disabled={alistBusy}
            onClick={() => void runAlist()}
          >
            {alistBusy ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <Radar className="h-3.5 w-3.5" />
            )}
            自动识别 Alist
          </Button>
        </div>
      }
      bodyClassName="p-0"
    >
      {alistNote ? (
        <div className="bg-line-soft/50 px-4 py-2 text-[12px] text-muted-ink">
          {alistNote}
        </div>
      ) : null}
      <div className="divide-y divide-line-soft">
        {pluginNames.map((plugin) => {
          const open = openPlugin === plugin;
          const values = plugins[plugin] ?? {};
          const connected = Boolean(pluginStatus[plugin]);
          return (
            <SettingsAccordion
              key={plugin}
              title={pluginLabels[plugin] ?? plugin}
              description={pluginDescriptions[plugin] ?? ""}
              icon={Plug}
              iconTone={connected ? "ok" : "neutral"}
              status={{
                label: connected ? "已连接" : "未配置",
                tone: connected ? "ok" : "neutral",
                dot: true,
              }}
              open={open}
              onToggle={() => setOpenPlugin(open ? null : plugin)}
            >
              <PluginFields
                plugin={plugin}
                values={values}
                onChange={(key, value) => updatePlugin(plugin, key, value)}
              />
              <div className="mt-2 flex items-center justify-between">
                <span className="font-mono text-[12px] uppercase tracking-[0.08em] text-subtle">
                  {plugin} · default_config
                </span>
              </div>
            </SettingsAccordion>
          );
        })}
      </div>
    </PageSection>
  );
}
