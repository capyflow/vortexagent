#!/usr/bin/env bash
# 一次性登录：用与 playwright MCP 相同的持久化 profile 打开小红书。
# 扫码登录后直接关闭窗口，cookies 会留在 profile 里，之后 agent 抓取自动复用。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PROFILE="$ROOT/agents/media-crawler/.browser"

BIN="$(ls -d "$HOME"/Library/Caches/ms-playwright/chromium-*/chrome-mac*/*.app/Contents/MacOS/* 2>/dev/null | head -1 || true)"
if [ -z "${BIN:-}" ]; then
  echo "未找到 playwright 的 Chromium，请先执行：npx -y playwright@latest install chromium" >&2
  exit 1
fi

mkdir -p "$PROFILE"
echo "profile: $PROFILE"
echo "在弹出的窗口里登录小红书，登录完成后关闭窗口即可（无需退出登录）。"
exec "$BIN" --user-data-dir="$PROFILE" --no-first-run --no-default-browser-check https://www.xiaohongshu.com
