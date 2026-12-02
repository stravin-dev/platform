import { readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";

const stylesPath = resolve(import.meta.dirname, "../src/styles.css");
const styleLines = readFileSync(stylesPath, "utf8")
  .split("\n")
  .map((line) => line.trim())
  .filter(Boolean);

if (
  styleLines[0] !== '@import "tailwindcss";' ||
  styleLines[1] !== '@source "../../../packages";'
) {
  console.error(
    `ERROR: ${stylesPath} must declare @source "../../../packages"; immediately after @import "tailwindcss";`,
  );
  process.exit(1);
}

const assetsDir = resolve(import.meta.dirname, "../dist/assets");
const cssFiles = readdirSync(assetsDir).filter((file) => file.endsWith(".css"));

if (cssFiles.length === 0) {
  console.error(`ERROR: No compiled CSS files found in ${assetsDir}`);
  process.exit(1);
}

const cssContent = cssFiles
  .map((file) => readFileSync(join(assetsDir, file), "utf8"))
  .join("\n");

// Workspace package classes from web/packages/{ui,review,settings} that MUST
// be present when Tailwind v4 @source "../../../packages" is working.
const requiredClasses = [
  "bg-rivet-terracotta",
  "bg-danger-subtle",
  "text-danger-fg",
  "bg-slate-900",
  "border-border-subtle",
  "max-w-md",
  "border-accent-review",
  "border-accent-run",
  "border-accent-gate",
  "border-strata-teal",
  "m-auto",
];

const missing = requiredClasses.filter((cls) => !cssContent.includes(`.${cls}`));

if (missing.length > 0) {
  console.error(
    `ERROR: Compiled CSS bundle (${cssFiles.join(", ")}) is missing expected workspace Tailwind classes: ${missing.join(", ")}`,
  );
  process.exit(1);
}

console.log(
  `CSS verification passed: ${cssFiles.join(", ")} (${cssContent.length} bytes) contains all ${requiredClasses.length} required workspace classes.`,
);
