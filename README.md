# ApexClaw

<p align="center">
  <img src="https://img.shields.io/github/stars/xAmarnath/ApexClaw?style=flat-square" alt="GitHub stars">
  <img src="https://img.shields.io/github/forks/xAmarnath/ApexClaw?style=flat-square" alt="GitHub forks">
  <img src="https://img.shields.io/github/license/xAmarnath/ApexClaw?style=flat-square" alt="License">
</p>

ApexClaw is a self-hosted AI assistant for Telegram. It can work with files, browse the web, run commands, schedule tasks, and remember facts and preferences across conversations. WhatsApp is available as an optional integration.

## Quick start

### Installer for Linux and macOS

With Git, Go 1.25 or later, and a C compiler installed, run the source installer. It installs the binary to `/usr/local/bin` or `~/.local/bin`.

```sh
curl -fsSLo install.sh https://raw.githubusercontent.com/xAmarnath/ApexClaw/master/install.sh
sh install.sh
```

Run `apexclaw` from the directory where you want to keep your settings and follow the terminal setup prompts. To update an installed binary, rerun the installer.

### Manual build

Build from source with Go 1.25 or later. Use a C compiler and enable CGO for SQLite features, including Telegram ingress storage and WhatsApp sessions.

```sh
git clone https://github.com/xAmarnath/ApexClaw.git
cd ApexClaw
cp .env.example .env
CGO_ENABLED=1 go build -o apexclaw .
```

Fill in your Telegram settings below, then start ApexClaw with `./apexclaw`. Keep credentials and session files on your machine.

### Model providers

ApexClaw supports Z.ai, NVIDIA, OpenRouter, Groq, and CodeBuddy. Choose the provider and model with Telegram’s `/settings` command. Use the provider’s credential settings or the variables in [`.env.example`](.env.example). For CodeBuddy, run `./apexclaw --codebuddy-login` and open [http://127.0.0.1:8788/codebuddy](http://127.0.0.1:8788/codebuddy) to sign in. Then stop the sign-in process and start ApexClaw normally.

### Telegram

| Setting | Where to get it |
| --- | --- |
| `TELEGRAM_BOT_TOKEN` | Create a bot with [@BotFather](https://t.me/BotFather). |
| `TELEGRAM_API_ID`, `TELEGRAM_API_HASH` | Create a Telegram API application at [my.telegram.org](https://my.telegram.org). |
| `OWNER_ID` | Use your numeric Telegram user ID. |

To transcribe Telegram voice notes, install `ffmpeg` and set `GOOGLE_SPEECH_API_KEY` in `.env`.

While a task is running, send a follow-up in a direct chat or reply to ApexClaw in the same group topic. ApexClaw pauses the previous work, applies your new instructions, and keeps the conversation context. Long tasks show the current activity, elapsed time, and tool steps finished in one editable message. Follow-ups update that same message. Use `/cancel` to stop the current conversation's task, `/status` to check it, or `/parallel` to start a separate task.

### WhatsApp

Set `WA_OWNER_ID` in `.env`, start ApexClaw, and scan the QR code displayed in the terminal from WhatsApp’s Linked Devices screen. The session is stored in `wasession.db`.

### Docker sandbox

To run the [sandbox Compose configuration](deploy/compose.sandbox.yaml), use a Linux host with rootless Docker and Docker Compose. Copy [`deploy/.env.sandbox.example`](deploy/.env.sandbox.example) to `deploy/.env.sandbox`, fill in your bot settings, then run `sh deploy/start-sandbox.sh` as your unprivileged Docker user.

## Built-in tools

ApexClaw batches independent reads and searches, and checks for installed dependencies before reinstalling anything. Verified dependency versions can be saved as project and environment notes for later requests.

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

To add a built-in tool, define a `ToolDef` in the `tools` package and add it to the list in [`tools/tools.go`](tools/tools.go). Run `go build ./...` before opening a pull request.

Report bugs and request features through [GitHub Issues](https://github.com/xAmarnath/ApexClaw/issues). For questions, contact [@roseloverx](https://t.me/roseloverx) on Telegram.

## License

ApexClaw is available under the [MIT License](LICENSE).
