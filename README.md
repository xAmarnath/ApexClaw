# ApexClaw

<p align="center">
  <img src="https://img.shields.io/github/stars/xAmarnath/ApexClaw?style=flat-square" alt="GitHub stars">
  <img src="https://img.shields.io/github/forks/xAmarnath/ApexClaw?style=flat-square" alt="GitHub forks">
  <img src="https://img.shields.io/github/license/xAmarnath/ApexClaw?style=flat-square" alt="License">
</p>

ApexClaw is a self-hosted AI assistant for Telegram and the web. It can work with files, browse the web, run commands, schedule tasks, and remember facts and preferences across conversations. WhatsApp is available as an optional integration.

## Quick start

Build from source with Go 1.25 or later. Use a C compiler and enable CGO for SQLite features, including Telegram ingress storage and WhatsApp sessions.

```sh
git clone https://github.com/xAmarnath/ApexClaw.git
cd ApexClaw
cp .env.example .env
go build -o apexclaw .
./apexclaw
```

Before starting the app, set a private `WEB_LOGIN_CODE` in `.env`. To keep the dashboard local, set `WEB_PORT=127.0.0.1:8080`, then open [http://127.0.0.1:8080](http://127.0.0.1:8080). Keep credentials and session files on your machine.

### Model providers

ApexClaw supports Z.ai, NVIDIA, OpenRouter, Groq, and CodeBuddy. Choose the provider and model in the web dashboard or with Telegram’s `/settings` command. Use the provider’s credential settings or the variables in [`.env.example`](.env.example). For CodeBuddy, open `/codebuddy` on your dashboard to sign in with your browser.

### Telegram

| Setting | Where to get it |
| --- | --- |
| `TELEGRAM_BOT_TOKEN` | Create a bot with [@BotFather](https://t.me/BotFather). |
| `TELEGRAM_API_ID`, `TELEGRAM_API_HASH` | Create a Telegram API application at [my.telegram.org](https://my.telegram.org). |
| `OWNER_ID` | Use your numeric Telegram user ID. |

For dashboard-only use, leave `TELEGRAM_BOT_TOKEN` empty. To transcribe Telegram voice notes, install `ffmpeg` and set `GOOGLE_SPEECH_API_KEY` in `.env`.

### WhatsApp

Set `WA_OWNER_ID` in `.env`, start ApexClaw, and scan the QR code displayed in the terminal from WhatsApp’s Linked Devices screen. The session is stored in `wasession.db`.

### Docker sandbox

The [sandbox Compose configuration](deploy/compose.sandbox.yaml) binds the dashboard to `127.0.0.1:18080`. On a Linux host with rootless Docker and Docker Compose, copy [`deploy/.env.sandbox.example`](deploy/.env.sandbox.example) to `deploy/.env.sandbox`, set a private login code and a random JWT secret, then run `sh deploy/start-sandbox.sh` as your unprivileged Docker user.

## Built-in tools

The registry in [`tools/tools.go`](tools/tools.go) defines the tool list. Some tools require a connected account, provider credentials, or a local executable. Set `TAVILY_API_KEY` for `tavily_search`.

| Category | Tools |
| --- | --- |
| Command execution | `exec`, `exec_chain`, `run_python` |
| System and app control | `system_info`, `process_list`, `kill_process`, `update_claw`, `restart_claw`, `kill_claw` |
| Files | `read_file`, `write_file`, `edit_file`, `append_file`, `grep_file`, `list_dir`, `create_dir`, `delete_file`, `move_file`, `search_files`, `read_tool_output` |
| Web and research | `web_fetch`, `web_search`, `tavily_search`, `camoufox_read`, `http_request`, `arxiv_search`, `hackernews_top`, `dns_lookup` |
| Data and time | `json_query`, `datetime` |
| Scheduling | `schedule_task`, `list_tasks`, `cancel_task`, `cancel_tasks_by_tag`, `pause_task`, `resume_task` |
| Skills and memory | `skill_list`, `skill_load`, `skill_save`, `skill_delete`, `memory_save`, `memory_recall`, `memory_forget` |
| Git | `git_status`, `git_diff`, `git_log`, `git_show`, `git_branch_list`, `git_commit`, `git_branch_create`, `git_checkout`, `git_pull`, `git_push` |
| GitHub | `gh_pr_view`, `gh_run_view` |
| Telegram messaging | `tg_send_message`, `tg_send_file`, `tg_send_photo`, `tg_send_album`, `tg_send_location`, `tg_send_message_buttons`, `tg_send_rich`, `tg_download`, `tg_get_file`, `tg_forward`, `tg_get_message`, `tg_edit_message`, `tg_delete_msg`, `tg_reply_message`, `tg_get_replies`, `tg_get_comments`, `tg_react` |
| Telegram chat management | `tg_pin_msg`, `tg_unpin_msg`, `tg_get_chat_info`, `tg_get_members`, `tg_broadcast`, `tg_create_invite`, `tg_get_profile_photos`, `tg_ban_user`, `tg_mute_user`, `tg_kick_user`, `tg_promote_admin`, `tg_demote_admin`, `set_bot_dp` |
| WhatsApp | `wa_send_message`, `wa_send_file`, `wa_get_contacts`, `wa_get_groups` |
| Z.ai | `zai_image_generate`, `zai_image_edit`, `zai_research`, `zai_agent` |

## Contributing

To add a built-in tool, define a `ToolDef` in the `tools` package and add it to the list in [`tools/tools.go`](tools/tools.go). Run `go test ./...` and `node --test frontend/stream.test.js` before opening a pull request.

Report bugs and request features through [GitHub Issues](https://github.com/xAmarnath/ApexClaw/issues). For questions, contact [@roseloverx](https://t.me/roseloverx) on Telegram.

## License

ApexClaw is available under the [MIT License](LICENSE).
