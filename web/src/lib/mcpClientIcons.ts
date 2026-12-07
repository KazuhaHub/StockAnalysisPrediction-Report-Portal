// Each assistant's own logo on the connect page, so people find theirs by sight. The marks come from
// @lobehub/icons-static-svg (MIT) and are imported as text, so only these files reach the bundle; the
// monochrome ones draw in currentColor and follow the theme. Keyed by the client's id in mcpClients.ts.
import claude from '@lobehub/icons-static-svg/icons/claude-color.svg?raw'
import openai from '@lobehub/icons-static-svg/icons/openai.svg?raw'
import workbuddy from '@lobehub/icons-static-svg/icons/workbuddy-color.svg?raw'
import cherry from '@lobehub/icons-static-svg/icons/cherrystudio-color.svg?raw'
import claudeCode from '@lobehub/icons-static-svg/icons/claudecode-color.svg?raw'
import codex from '@lobehub/icons-static-svg/icons/codex-color.svg?raw'
import geminiCli from '@lobehub/icons-static-svg/icons/geminicli-color.svg?raw'
import copilot from '@lobehub/icons-static-svg/icons/githubcopilot.svg?raw'
import cline from '@lobehub/icons-static-svg/icons/cline.svg?raw'
import qwen from '@lobehub/icons-static-svg/icons/qwen-color.svg?raw'
import kimi from '@lobehub/icons-static-svg/icons/kimi-color.svg?raw'
import codebuddy from '@lobehub/icons-static-svg/icons/codebuddy-color.svg?raw'
import trae from '@lobehub/icons-static-svg/icons/trae-color.svg?raw'

export const MCP_CLIENT_ICONS: Record<string, string> = {
  claude,
  chatgpt: openai,
  workbuddy,
  cherry,
  'claude-code': claudeCode,
  codex,
  'gemini-cli': geminiCli,
  vscode: copilot,
  cline,
  'qwen-code': qwen,
  'kimi-cli': kimi,
  codebuddy,
  trae,
}
