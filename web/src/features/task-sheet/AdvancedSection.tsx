import { useId } from "react";
import { ShieldAlert } from "lucide-react";
import { Field, FieldDescription, FieldLabel } from "../../components/ui/field";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../../components/ui/select";
import { SwitchField } from "../../components/SwitchField";
import {
  resaveDescription,
  resaveLabel,
  resaveWarning,
  sectionTitle,
} from "./constants";
import {
  PRIORITY_HINT,
  PRIORITY_LABEL,
  PRIORITY_OPTIONS,
  priorityOf,
} from "./priority";
import { useTaskDraftContext } from "./TaskDraftContext";

/**
 * 「高级」分组：队列优先级 + 同名重存。两个都决定"什么时候、按什么顺序落盘"，
 * 所以和匹配/插件分开，并把后果与用法写清楚。
 */
export function AdvancedSection() {
  const { draft, update } = useTaskDraftContext();
  const priorityId = useId();
  const resave = Boolean(draft.resave);
  // 仅下载任务也进同一个下载队列，优先级对它同样有意义；同名重存只作用于转存。
  const downloadOnly = Boolean(draft.download_only);
  return (
    <section className="space-y-3 border-t border-line pt-3.5">
      <h3 className={sectionTitle}>高级</h3>

      <Field>
        <FieldLabel htmlFor={priorityId}>{PRIORITY_LABEL}</FieldLabel>
        <Select
          value={priorityOf(draft.priority)}
          items={PRIORITY_OPTIONS}
          onValueChange={(value) => update("priority", priorityOf(value))}
        >
          <SelectTrigger id={priorityId} className="h-8" aria-label="队列优先级">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {PRIORITY_OPTIONS.map((option) => (
              <SelectItem key={option.value} value={option.value}>
                {option.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <FieldDescription>{PRIORITY_HINT}</FieldDescription>
      </Field>

      {downloadOnly ? null : (
        <>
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
        </>
      )}
    </section>
  );
}
