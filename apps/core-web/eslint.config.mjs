import { dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { FlatCompat } from "@eslint/eslintrc";

const __filename = fileURLToPath(import.meta.url);
const __dirname = dirname(__filename);

const compat = new FlatCompat({
  baseDirectory: __dirname,
});

const eslintConfig = [
  {
    ignores: [
      "node_modules/**",
      ".next/**",
      "out/**",
      "build/**",
      "next-env.d.ts",
      "mcp-stdio.mjs",
      "test-results/**",
      "../../ui/**",
      "../../internal/ui/static/**",
      // Taboo paths (crypto/vault/secrets, auth/sessions, enrollment/tokens, audit chain)
      "src/lib/vault.ts",
      "src/lib/vault/**",
      "src/lib/auth.ts",
      "src/lib/internalToken.ts",
      "src/instrumentation.ts",
      "src/middleware.ts",
      "src/app/api/auth/**",
      "src/lib/mcp/mcpAuthAndExecution.ts",
      "src/lib/enrollmentCommands.ts",
      "src/app/api/tokens/**",
    ],
  },
  ...compat.extends("next/core-web-vitals"),
];

export default eslintConfig;
