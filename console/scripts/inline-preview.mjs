// Folds the preview build into one self-contained HTML file
// (dist-preview/index.html) that opens straight from disk.
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const dir = "dist-preview";
let html = readFileSync(join(dir, "preview.html"), "utf8");
html = html.replace(/<script type="module" crossorigin src="\.\/([^"]+)"><\/script>/, (_, f) =>
  `<script type="module">${readFileSync(join(dir, f), "utf8").replace(/<\/script/g, "<\\/script")}</script>`);
html = html.replace(/<link rel="stylesheet" crossorigin href="\.\/([^"]+)">/, (_, f) => `<style>${readFileSync(join(dir, f), "utf8")}</style>`);
if (/src="\.\/assets|href="\.\/assets/.test(html)) throw new Error("an asset was not inlined");
writeFileSync(join(dir, "index.html"), html);
console.log(`${dir}/index.html: ${(html.length / 1024).toFixed(0)} KB`);
