import { ShieldAlert } from "lucide-react";
import { SwitchField } from "../../components/SwitchField";
import {
  resaveDescription,
  resaveLabel,
  resaveWarning,
  sectionTitle,
} from "./constants";
import { useTaskDraftContext } from "./TaskDraftContext";

/**
 * 「高级」分组：目前只有「同名重存」。这类开关会改动目标目录里的既有文件，
 * 所以和普通的匹配/插件设置分开放，并且要把后果写清楚。
 */
export function AdvancedSection() {
  const { draft, update } = useTaskDraftContext();
  const resave = Boolean(draft.resave);
  return (
    <section className="space-y-3 border-t border-line pt-3.5">
      <h3 className={sectionTitle}>高级</h3>
      <SwitchField
        label={resaveLabel}
        description={resaveDescription}
        checked={resave}
        onCheckedChange={(checked) => update("resave", checked)}
      />
      {resave ? (
        <div className="flex items-start gap-2 rounded-md border border-warn/30 bg-warn-soft px-2.5 py-1.5 text-[12px] leading-5 text-warn">
          <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <span>{resaveWarning}</span>
        </div>
      ) : null}
    </section>
  );
}
