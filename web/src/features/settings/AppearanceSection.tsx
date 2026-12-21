import { Monitor, Moon, Sun } from "lucide-react";
import { PageSection } from "../../components/PageSection";
import { Tabs, TabsList, TabsTrigger } from "../../components/ui/tabs";
import { themeLabels, type ThemeMode } from "../../lib/theme";
import { useSettingsSelector } from "./SettingsContext";

const themeIcons = {
  system: Monitor,
  light: Sun,
  dark: Moon,
} as const;

export function AppearanceSection() {
  const theme = useSettingsSelector((value) => value.theme);
  const onThemeChange = useSettingsSelector((value) => value.onThemeChange);

  return (
    <PageSection
      id="settings-appearance"
      title="外观"
      description="只影响当前浏览器，不写入配置文件。"
    >
      <Tabs
        value={theme}
        onValueChange={(value) => onThemeChange(value as ThemeMode)}
        className="max-w-[320px]"
      >
        <TabsList className="w-full">
          {(Object.keys(themeLabels) as ThemeMode[]).map((mode) => {
            const Icon = themeIcons[mode];
            return (
              <TabsTrigger
                key={mode}
                value={mode}
                className="text-[12px]"
                icon={<Icon />}
              >
                {themeLabels[mode]}
              </TabsTrigger>
            );
          })}
        </TabsList>
      </Tabs>
    </PageSection>
  );
}
