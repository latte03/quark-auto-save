import { defineConfig } from "vitest/config";

export default defineConfig({
  // 与 vite.config.ts 保持一致：src 里的 UI 原语（ui/field、ui/select …）用 `@/…`
  // 相互引用，测试环境不解析这个别名的话，任何 import 到它们的组件都跑不起来。
  resolve: {
    alias: {
      "@": new URL("./src", import.meta.url).pathname,
    },
  },
  test: {
    include: ["src/test/**/*.test.ts"],
    environment: "node",
  },
});
