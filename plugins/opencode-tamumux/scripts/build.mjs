import { mkdir, writeFile, readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

// Zero-dependency TypeScript emitter using Node 25 built-in stripTypeScriptTypes or clean transform
// so the plugin builds reliably offline without external registry fetches.
const __dirname = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(__dirname, "..");
const srcFile = path.join(root, "src", "index.ts");
const distDir = path.join(root, "dist");

await mkdir(distDir, { recursive: true });
const tsSource = await readFile(srcFile, "utf8");

let jsSource;
try {
  const mod = await import("node:module");
  if (typeof mod.stripTypeScriptTypes === "function") {
    jsSource = mod.stripTypeScriptTypes(tsSource, { mode: "strip" });
  }
} catch {
  // Fallback handled below
}

if (!jsSource) {
  throw new Error("Node.js >= 22.6 with stripTypeScriptTypes is required to build opencode-tamumux without tsc.");
}

await writeFile(path.join(distDir, "index.js"), jsSource, "utf8");

const dts = `export interface TamuMuxPluginOptions {
  gatewayOrigin?: string;
  cliBinary?: string;
  profile?: string;
  timeoutMs?: number;
}
export interface HealthResult {
  reachable: boolean;
  origin: string;
  statusCode?: number;
  service?: string;
  version?: string;
  error?: string;
}
export interface ReadOnlyStatusResult {
  ok: boolean;
  summary: string;
  data?: Record<string, unknown>;
  error?: string;
}
export declare function checkGatewayHealth(origin?: string, timeoutMs?: number): Promise<HealthResult>;
export declare function fetchReadOnlyStatus(opts?: TamuMuxPluginOptions): Promise<ReadOnlyStatusResult>;
export declare function formatStatusSummary(status: Record<string, unknown>): string;
export declare function isAdminCommandBlocked(commandText: string): boolean;
export declare function TamuMuxPlugin(ctx?: Record<string, unknown>, opts?: TamuMuxPluginOptions): Promise<Record<string, unknown>>;
declare const plugin: { id: string; setup(ctx: Record<string, unknown>): Promise<Record<string, unknown> | void> };
export default plugin;
`;
await writeFile(path.join(distDir, "index.d.ts"), dts, "utf8");
console.log("Built plugins/opencode-tamumux/dist/index.js and dist/index.d.ts");
