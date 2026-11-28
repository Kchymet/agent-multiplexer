#!/usr/bin/env bash
# Example pass-through launcher for Claude Code.
#
# amux supplies the model, permission policy, resume flags and prompt as separate
# arguments. A wrapper must preserve those boundaries, including on restart.
# Copy this file to the path below and make it executable before opting in:
#
#     export GWYN_CLAUDE_BIN="$HOME/.config/gwyn/claude-launch.sh"
#
# amux sets, on the agent's window:
# GWYN_X takes precedence over the legacy AMUX_X spelling, including empty values.
#
#   GWYN_MODE       task | loop
#   GWYN_WORKGROUP  the agent's own amux id (GWYN_WORKSPACE = back-compat alias)
#   GWYN_ROOT       the id of the workgroup it belongs to
#   GWYN_AGENT      the agent kind (claude)
#
# Customize host launch settings through GWYN_PERMISSION_MODE before starting
# the daemon. GWYN_MODE is intent metadata; use Claude's native conversation
# commands or an explicit task prompt to request a loop. Do not turn "$*" into
# a prompt: it would consume amux's --resume/--model/--permission-mode flags.
# Ensure `claude` on PATH resolves to the real binary, not this wrapper.
set -euo pipefail

exec claude "$@"
