import { createElement, type ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { Task } from "../../lib/types";
import { emptyTask } from "../../features/task-sheet/constants";
import {
  TaskDraftProvider,
  type TaskDraftContextValue,
} from "../../features/task-sheet/TaskDraftContext";

/** 造一份任务草稿：默认值来自真实的 emptyTask，只覆盖传进来的字段。 */
export function draftTask(overrides: Partial<Task> = {}): Task {
  return { ...structuredClone(emptyTask), taskname: "黑镜", ...overrides };
}

/** 用真实的 TaskDraftProvider 包住被测分组，只断言控件与文案。 */
export function renderInDraft(task: Task, child: ReactNode): string {
  const value: TaskDraftContextValue = {
    draft: task,
    setDraft: () => {},
    update: () => {},
    updateAddition: () => {},
    magicRegex: [],
    pluginDefaults: {},
    search: {
      show: false,
      setShow: () => {},
      query: "",
      setQuery: () => {},
      hits: [],
      messages: [],
      searching: false,
      previewHit: null,
      setPreviewHit: () => {},
      resolvingKey: "",
      resolveError: "",
      openPreview: async () => {},
    },
    link: {
      state: "unknown",
      validating: false,
      validate: async () => {},
      reset: () => {},
      markOk: () => {},
    },
    searchReady: true,
    onOpenSettings: () => {},
    openPicker: () => {},
  };
  return renderToStaticMarkup(createElement(TaskDraftProvider, { value }, child));
}
