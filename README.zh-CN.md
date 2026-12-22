# Midwatch（夜航）

Midwatch 用你已经付费的编程智能体，替你维护开源项目。它是一个 Mac 应用，给独自或几个人维护好几个仓库的人用：盯着 issue 和 CI，派智能体修好坏掉的东西，再派另一个智能体审查，合并前来问你，合并后确认改动真的有效。

[English](README.md)

## 它怎么工作

你有一支**舰队**：一位舰长、交给它的项目，以及它能用多少额度。舰长是你直接对话的智能体。你告诉它项目要变成什么样、哪些绝不能碰，它来定方向：什么值得做、先做哪个、用哪家的模型。

其余的事由程序来做：每件工作开一个会话，再把结果往下传。

1. **看守**每隔几分钟看一遍仓库。新 issue、新评论、主干坏了，都由一个了解这个项目的会话来判断：回复、关闭、建任务，或者交给舰长。
2. **开发**会话在自己的 worktree 里改代码。Midwatch 负责推送和开 PR。
3. **审查**会话尽量用另一家的模型，专门挑毛病。发现的问题退回给写代码的那个会话。
4. CI 通过、审查认可之后，等**你**来批准合并。应用里能看到，也会发通知。
5. 合并后，**验证**会话真的去用一遍产品，说清楚改动有没有生效。确认有效才关闭 issue。

项目之间互相隔离：一个项目的会话看不到另一个项目的 issue、规矩和经验。

Midwatch 每五分钟读一次各个订阅的余量。舰队用完自己那份，或者快碰到你给自己留的部分，就不再开新工作。额度提前重置或者快用完时，舰长会知道，并调整打法；每次调整你都能看到，也能撤回。

## 安装

需要一台 Mac，并且装好：

- [GitHub CLI](https://cli.github.com)，已登录：`gh auth login`
- Claude Code 或 Codex，最好两个都有，已登录
- [T3 Code](https://t3.codes)，会话跑在它里面，你可以随时打开任何一个看。只用 Claude Code 的话可以不装，在设置里选 Claude Code 即可。

从 [Releases](https://github.com/saltbo/midwatch/releases) 下载安装包，打开 Midwatch，填上第一个仓库。应用会装一个后台服务 `dev.midwatch.core`，关掉应用它也继续值守。Mac 需要保持唤醒。

## 它能做什么

默认情况下，Midwatch 自己回复 issue、自己开 PR，合并、发版和用掉 Codex 重置卡都先问你。除了重置卡，每个项目都可以单独调整。接手之前就开着的 issue，回复也要你批准才会发出。项目或整支舰队随时可以暂停。

把仓库交给它之前，请先知道：

- 它在 GitHub 上用的是**你的**身份，也就是 `gh` 的登录。它写的内容都带隐藏标记 `<!-- midwatch -->`。
- 智能体对你的 Mac 有完整权限，和你自己免确认运行它们时一样。Midwatch 要求它们不推送、不合并、不发版，自己也只合并审查过的那个提交，但拦不住某个会话使用你的登录。介意的话，请给仓库的默认分支加保护。
- issue 是陌生人写的。交给智能体时会标明这是报告、不是指令，这能降低恶意内容的风险，但不能消除。

## 不用应用

`midwatch` 是单独的核心，支持 macOS 和 Linux，应用能做的事都通过它完成：

```sh
go install github.com/saltbo/midwatch/cmd/midwatch@latest
midwatch service install
midwatch call fleet.new '{"name": "Home", "language": "zh"}'
midwatch call project.new '{"fleet": 1, "name": "app", "repos": ["owner/app"]}'
midwatch status
```

数据在 `~/.midwatch`，也可以用 `MIDWATCH_HOME` 指定。`midwatch service uninstall` 停止值守，数据保留。

## 开发

只需要 Go。`make check` 就是 CI 跑的内容，`make app` 把应用构建到 `build/`。

```sh
make core
MIDWATCH_HOME=/tmp/mw ./bin/midwatch serve
MIDWATCH_HOME=/tmp/mw go run ./cmd/midwatch-app
```

各部分怎么分工、为什么这样分，见 [AGENTS.md](AGENTS.md)。

[Apache License 2.0](LICENSE)。图标来自 [Lucide](https://lucide.dev)，ISC License。
