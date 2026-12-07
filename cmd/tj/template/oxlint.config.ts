import { defineConfig } from "oxlint";
import solidV2 from "eslint-plugin-solid/configs/v2";

export default defineConfig({
  plugins: ["typescript", "unicorn", "oxc", "import"],
  jsPlugins: ["eslint-plugin-solid"],
  categories: {
    correctness: "error",
    suspicious: "warn",
  },
  ignorePatterns: ["web/dist/**", "web/file-routes.d.ts"],
  settings: solidV2.settings,
  rules: {
    ...solidV2.rules,
    "import/no-unassigned-import": [
      "warn",
      { allow: ["**/*.css", "@testing-library/jest-dom/vitest"] },
    ],
  },
});
