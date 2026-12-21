export type PreviewRule = {
  id: string;
  pattern: string;
  replace: string;
};

/** 预览结果只由样本、匹配表达式与替换表达式决定，与规则名称无关。 */
export function previewSignature(
  sample: string,
  rule: Pick<PreviewRule, "pattern" | "replace">,
): string {
  return JSON.stringify([sample, rule.pattern, rule.replace]);
}

/**
 * 找出相对上次已排程/已完成的签名真正变化的规则。
 * 只改规则名、其它规则字段不变时不会命中。
 */
export function changedPreviewRules<T extends PreviewRule>(
  rules: readonly T[],
  scheduled: ReadonlyMap<string, string>,
  sample: string,
): T[] {
  return rules.filter(
    (rule) => scheduled.get(rule.id) !== previewSignature(sample, rule),
  );
}
