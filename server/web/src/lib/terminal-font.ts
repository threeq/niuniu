/**
 * xterm.js 字体栈。
 *
 * 必须把跨平台等宽字体排在 CJK 回退字体之前：早期顺序是
 * Consolas → Microsoft YaHei UI → PingFang SC，macOS 上前两者都不存在，
 * 终端 Latin 字符会回退到比例字体 PingFang SC，字符间距/对齐畸形。
 * macOS 自带 Menlo / Monaco，Windows 有 Consolas / Cascadia Mono，
 * Linux 有 DejaVu Sans Mono / Liberation Mono；CJK 仅作为缺字回退。
 */
export const TERMINAL_FONT_FAMILY =
  '"JetBrains Mono", "Fira Code", "SF Mono", Menlo, Monaco, Consolas, "Cascadia Mono", "DejaVu Sans Mono", "Liberation Mono", "Noto Sans Mono CJK SC", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei UI", "Noto Sans CJK SC", monospace';
