import { Field, FieldDescription, FieldLabel } from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../../components/ui/select";
import { SwitchField } from "../../components/SwitchField";
import type { WatchSpec } from "../../lib/types";
import { sectionTitle } from "./constants";
import { useTaskDraftContext } from "./TaskDraftContext";

export function WatchSection() {
  const { draft, update } = useTaskDraftContext();
  const watch = draft.watch ?? {};
  const setWatch = <K extends keyof WatchSpec>(key: K, value: WatchSpec[K]) => {
    update("watch", { ...watch, [key]: value });
  };

  return (
    <section className="space-y-3">
      <h3 className={sectionTitle}>追更设置</h3>
      <div className="grid gap-3 md:grid-cols-2">
        <Field>
          <FieldLabel htmlFor="watch-title">片名</FieldLabel>
          <Input
            id="watch-title"
            value={watch.title ?? ""}
            onChange={(event) => setWatch("title", event.target.value)}
            placeholder={draft.taskname || "用于搜索与规范命名"}
          />
          <FieldDescription>留空时使用任务名称。</FieldDescription>
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-kind">媒体类型</FieldLabel>
          <Select
            value={watch.kind || "tv"}
            onValueChange={(value) =>
              setWatch("kind", value as WatchSpec["kind"])
            }
          >
            <SelectTrigger id="watch-kind">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="tv">剧集</SelectItem>
              <SelectItem value="movie">电影</SelectItem>
              <SelectItem value="anime">动漫</SelectItem>
            </SelectContent>
          </Select>
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-year">年份</FieldLabel>
          <Input
            id="watch-year"
            value={watch.year ?? ""}
            inputMode="numeric"
            maxLength={4}
            onChange={(event) => setWatch("year", event.target.value)}
            placeholder="例如 2026"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-season">季</FieldLabel>
          <Input
            id="watch-season"
            type="number"
            min={0}
            max={50}
            value={watch.season || ""}
            onChange={(event) =>
              setWatch("season", Number.parseInt(event.target.value, 10) || 0)
            }
            placeholder="1"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-keywords">搜索关键词</FieldLabel>
          <Input
            id="watch-keywords"
            value={watch.keywords ?? ""}
            onChange={(event) => setWatch("keywords", event.target.value)}
            placeholder="留空时使用片名与别名，最多取 3 个"
          />
          <FieldDescription>关键词只扩展搜索，不参与片名身份匹配。</FieldDescription>
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-aliases">片名别名</FieldLabel>
          <Input
            id="watch-aliases"
            value={watch.aliases ?? ""}
            onChange={(event) => setWatch("aliases", event.target.value)}
            placeholder="逗号分隔"
          />
          <FieldDescription>别名与片名一起参与身份匹配和别名学习。</FieldDescription>
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-include">必须包含</FieldLabel>
          <Input
            id="watch-include"
            value={watch.include_words ?? ""}
            onChange={(event) => setWatch("include_words", event.target.value)}
            placeholder="任一命中的词，逗号分隔"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-exclude">排除词</FieldLabel>
          <Input
            id="watch-exclude"
            value={watch.exclude_words ?? ""}
            onChange={(event) => setWatch("exclude_words", event.target.value)}
            placeholder="预告,花絮,解说,速看,片段,片花"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-quality">画质偏好</FieldLabel>
          <Select
            value={watch.quality_pref || "auto"}
            onValueChange={(value) =>
              setWatch("quality_pref", value as WatchSpec["quality_pref"])
            }
          >
            <SelectTrigger id="watch-quality">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="auto">自动</SelectItem>
              <SelectItem value="4k">4K</SelectItem>
              <SelectItem value="1080p">1080P</SelectItem>
            </SelectContent>
          </Select>
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-skip">已看 / 跳过集</FieldLabel>
          <Input
            id="watch-skip"
            value={watch.skip_units ?? ""}
            onChange={(event) => setWatch("skip_units", event.target.value)}
            placeholder="例如 1-10,S02E01-05"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-expected">期望集数</FieldLabel>
          <Input
            id="watch-expected"
            type="number"
            min={0}
            max={5000}
            value={watch.expected_episodes || ""}
            onChange={(event) =>
              setWatch(
                "expected_episodes",
                Number.parseInt(event.target.value, 10) || 0,
              )
            }
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-duration">单集时长（分钟）</FieldLabel>
          <Input
            id="watch-duration"
            type="number"
            min={0}
            max={600}
            value={watch.duration_minutes || ""}
            onChange={(event) =>
              setWatch(
                "duration_minutes",
                Number.parseInt(event.target.value, 10) || 0,
              )
            }
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-pubdate">首播日期</FieldLabel>
          <Input
            id="watch-pubdate"
            value={watch.pubdate ?? ""}
            onChange={(event) => setWatch("pubdate", event.target.value)}
            placeholder="YYYYMMDD"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-cadence">更新节奏（天/集）</FieldLabel>
          <Input
            id="watch-cadence"
            type="number"
            min={0}
            max={31}
            value={watch.cadence_days || ""}
            onChange={(event) =>
              setWatch(
                "cadence_days",
                Number.parseInt(event.target.value, 10) || 0,
              )
            }
            placeholder="0 自动推断"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-candidates">最多扫描候选</FieldLabel>
          <Input
            id="watch-candidates"
            type="number"
            min={0}
            max={10}
            value={watch.max_candidates || ""}
            onChange={(event) =>
              setWatch(
                "max_candidates",
                Number.parseInt(event.target.value, 10) || 0,
              )
            }
            placeholder="4"
          />
        </Field>
        <Field>
          <FieldLabel htmlFor="watch-saves">单次最多补更</FieldLabel>
          <Input
            id="watch-saves"
            type="number"
            min={0}
            max={200}
            value={watch.max_saves || ""}
            onChange={(event) =>
              setWatch("max_saves", Number.parseInt(event.target.value, 10) || 0)
            }
            placeholder="30"
          />
        </Field>
      </div>
      <SwitchField
        label="定时运行自动转存"
        description="默认关闭：定时运行只预览并记录结果，手动运行或打开此开关才会真正转存。"
        checked={watch.auto_save === true}
        onCheckedChange={(checked) => setWatch("auto_save", checked)}
      />
    </section>
  );
}
