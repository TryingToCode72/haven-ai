# Haven

A private AI assistant for Windows that runs open-weight language models **entirely on your own PC**, on the CPU. No account, no cloud, works offline after the one-time model download.

Built for an ordinary PC: a 12th-gen Intel Core i5 with 16 GB of RAM, keeping Haven plus the model under 8 GB.

## Models

| Model | Quality | Memory in use | Download | Notes |
|---|---|---|---|---|
| **Qwen3.5 9B** (default) | Best: well above GPT-3.5 on reasoning, maths and coding benchmarks | about 6.6 GB (7.2 GB with picture reading) | 6.6 GB | Apache 2.0 |
| Gemma 4 E4B | Good everyday chat, many languages; about twice as fast | about 5.9 GB | 6.0 GB | Apache 2.0 |
| Qwen3.5 4B | Lightest; still ahead of GPT-3.5 on most tests | about 4.2 GB | 3.4 GB | Apache 2.0 |

All at 4-bit (Q4_K_M, GGUF by Unsloth), downloaded from Hugging Face at pinned revisions and checked with SHA-256. Any other GGUF file dropped into the models folder shows up too.

## Features

- Chat with streaming answers, Markdown, tables, code highlighting with copy buttons, and LaTeX maths
- **Think** mode: the model reasons step by step first (shown in a collapsible "Thought for 12s" panel)
- Attach files: PDF, Word, Excel, PowerPoint, text and code, and **pictures** (the model reads them)
- Chat history with search (Ctrl+K), pinning, renaming, export to Markdown
- Edit and resend your message, regenerate answers, stop at any time (Esc)
- Personalisation: your name, custom instructions, and **memory** facts used in every chat
- Model manager: download with pause/resume, switch models, delete
- Light and dark themes, text size, reduced motion, keyboard shortcuts (Ctrl+/)
- Right-to-left text (Hebrew, Arabic) shown correctly

## How it works

`Haven.exe` is a single Go program (~30 MB). It embeds:
- the chat UI (HTML/CSS/JS, shown in a WebView2 window; falls back to your browser if WebView2 is missing), and
- the [llama.cpp](https://github.com/ggml-org/llama.cpp) server built for Windows with CPU-specific variants (SSE4.2 through AVX-512), which it extracts to `%LOCALAPPDATA%\Haven\engine` on first run.

Memory is kept low by loading the model into RAM once (no mmap double-counting with weight repacking), a small prompt cache, one conversation slot, and loading picture support only when a chat has a picture (with an 8-bit conversation cache in that case). Everything listens on 127.0.0.1 only and is locked with random tokens.

Data lives in `%LOCALAPPDATA%\Haven` (chats, settings, models). Set `HAVEN_DATA_DIR` or `--data-dir` to move it.

## Build

```bash
sudo apt-get install mingw-w64 ninja-build cmake zip   # plus Go 1.24+
build/build.sh windows      # -> dist/Haven.exe
build/build.sh linux        # -> dist/haven (opens in your browser)
```

`Haven.exe --selftest` downloads a tiny model, chats with it, reads an attached file, tries Think mode, and checks storage. GitHub Actions runs it on real Windows for every push and takes a screenshot of the window.
