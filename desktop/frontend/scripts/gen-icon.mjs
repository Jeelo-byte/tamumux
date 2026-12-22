// Renders a 512x512 TamuMux app icon: #db2777 rounded square with a crisp white T.
// Writes desktop/build/appicon.png (Wails embed) and a matching SVG source.
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { Resvg } from "@resvg/resvg-js";

const here = dirname(fileURLToPath(import.meta.url));
const desktopRoot = join(here, "..", "..");
const outPng = join(desktopRoot, "build", "appicon.png");
const outSvg = join(desktopRoot, "build", "appicon.svg");

const svg = `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" width="512" height="512" viewBox="0 0 512 512">
  <rect width="512" height="512" rx="112" fill="#db2777"/>
  <rect x="112" y="132" width="288" height="64" rx="8" fill="#ffffff"/>
  <rect x="224" y="132" width="64" height="248" rx="8" fill="#ffffff"/>
</svg>
`;

mkdirSync(dirname(outPng), { recursive: true });
writeFileSync(outSvg, svg);

const resvg = new Resvg(svg, {
  fitTo: { mode: "width", value: 512 },
  background: "rgba(0,0,0,0)",
});
const png = resvg.render().asPng();
writeFileSync(outPng, png);
console.log(`wrote ${outPng} (${png.length} bytes)`);
