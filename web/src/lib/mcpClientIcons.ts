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
import gemini from '@lobehub/icons-static-svg/icons/gemini-color.svg?raw'
import mistral from '@lobehub/icons-static-svg/icons/mistral-color.svg?raw'
import perplexity from '@lobehub/icons-static-svg/icons/perplexity-color.svg?raw'
import openwebui from '@lobehub/icons-static-svg/icons/openwebui.svg?raw'
import lmstudio from '@lobehub/icons-static-svg/icons/lmstudio.svg?raw'
import cursor from '@lobehub/icons-static-svg/icons/cursor.svg?raw'
import windsurf from '@lobehub/icons-static-svg/icons/windsurf.svg?raw'
import roo from '@lobehub/icons-static-svg/icons/roocode.svg?raw'
import kilo from '@lobehub/icons-static-svg/icons/kilocode.svg?raw'
import kiro from '@lobehub/icons-static-svg/icons/kiro-color.svg?raw'
import opencode from '@lobehub/icons-static-svg/icons/opencode.svg?raw'
import goose from '@lobehub/icons-static-svg/icons/goose.svg?raw'
import mcp from '@lobehub/icons-static-svg/icons/mcp.svg?raw'

// A client with no mark in the package (Chatbox, Msty Studio, AnythingLLM, JetBrains, Zed, Warp, Visual Studio,
// Android Studio, GitHub Copilot CLI) has no entry; the page draws a generic icon.
export const MCP_CLIENT_ICONS: Record<string, string> = {
  claude,
  chatgpt: openai,
  gemini,
  mistral,
  perplexity,
  openwebui,
  lmstudio,
  'other-chat': mcp,
  'other-dev': mcp,
  cursor,
  windsurf,
  roo,
  kilo,
  kiro,
  opencode,
  goose,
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
