#!/bin/sh
# skopos capture hook for codex (UserPromptSubmit): sends the prompt you
# typed to skopos when capture is on (client.capture = true, or
# SKOPOS_CAPTURE=1); `skopos capture hook` checks that itself. In the
# background and silent: the prompt never waits on it.
INPUT=$(cat)
command -v skopos >/dev/null 2>&1 || exit 0
(printf '%s' "$INPUT" | skopos capture hook --agent codex >/dev/null 2>&1 &)
exit 0
