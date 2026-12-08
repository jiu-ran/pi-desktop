// 「本机 pi 在哪」这条链路的守门：
// macOS / Linux 从图形界面启动时拿不到用户 shell 的 PATH，如果只信 PATH，
// 就会出现「终端里 pi 好好的、设置里说没识别到」。这里钉住三件事：
//   1) 启动时会把登录 shell 的 PATH 并进来；
//   2) 候选目录覆盖 nvm / pnpm / volta / asdf 这些真实落点；
//   3) 设置页的徽章不能「没识别到」还显示绿色的「自动识别」。
import { readFileSync } from "node:fs";
import { assert } from "./support/harness.ts";

const root = new URL("../../", import.meta.url);
const read = (rel: string): string => readFileSync(new URL(rel, root), "utf8");

const mainGo = read("cmd/pi-desktop/main.go");
const entryGo = read("internal/host/entry.go");
const shellPathGo = read("internal/host/shellpath.go");
const settingsVue = read("packages/ui/src/components/overlays/settings/PiCliSettings.vue");

// 1) 启动早期就把登录 shell 的 PATH 并进来（必须在 configureAppMenu / host.New 之前）。
assert(
  /host\.ConfigureLogs\(\)\n[\s\S]{0,400}?host\.EnrichPATHFromLoginShell\(\)\n[\s\S]{0,200}?h := host\.New\(\)/.test(mainGo),
  "main.go 应在 host.New() 之前调用 host.EnrichPATHFromLoginShell()",
);
assert(/func EnrichPATHFromLoginShell\(\) string \{/.test(shellPathGo), "shellpath.go 应提供 EnrichPATHFromLoginShell");
assert(/"-ilc"/.test(shellPathGo), "取登录 shell 的 PATH 要用交互式 + 登录（-ilc），否则 .zshrc 里的 PATH 读不到");
assert(/os\.Setenv\("PATH"/.test(shellPathGo), "要把结果写回进程环境，子进程与终端才能共用");

// 2) 候选目录与 node 兜底。
for (const needle of [
  'filepath.Join(home, "Library", "pnpm")',
  'filepath.Join(home, ".local", "share", "pnpm")',
  'filepath.Join(home, ".volta", "bin")',
  'filepath.Join(home, ".asdf", "shims")',
  'filepath.Join(home, ".npm-global", "bin")',
  "nvmNodeBins(home)",
]) {
  assert(entryGo.includes(needle), `piUnixCandidateDirs 应包含 ${needle}（macOS/Linux 的真实安装落点）`);
}
assert(/func findNodeBinary\(\) string \{/.test(entryGo), "应有 findNodeBinary 兜底找 node");
assert(
  !/node := findExecutableOnPath\("node"\)/.test(entryGo),
  "找 node 不能只看 PATH：npm 装的 pi 是 #!/usr/bin/env node 脚本，PATH 里没有 node 就跑不起来",
);

// 3) 设置页徽章只描述真正生效的来源。
assert(/const piPathPill = computed\(\(\) => \{/.test(settingsVue), "「Pi 路径」徽章应由 piPathPill 计算");
assert(
  /if \(!state\.pi\.found\) return \{ tone: "err", label: "未识别" \}/.test(settingsVue),
  "没识别到 pi 时徽章应显示「未识别」（err），不能是绿色的「自动识别」",
);
assert(
  !/settings-status-pill" :class="appSettings\.piCustomPath \? 'warn' : 'ok'"/.test(settingsVue),
  "徽章不能只看 piCustomPath 是否为空就报「自动识别」",
);
