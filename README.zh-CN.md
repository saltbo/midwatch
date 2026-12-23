# Midwatch（夜航）

Midwatch 用你已经付费的编程智能体，替你维护开源项目。它是一个 Mac 应用，给独自或几个人维护好几个仓库的人用：舰长看着仓库里发生的事，决定什么值得做，再派智能体把每件事做到底，从复现问题一直到在线上确认修好了。

[English](README.md)

## 它怎么工作

你有一支**舰队**：一位舰长、交给它的项目、一群船员，以及它能用多少额度。

**舰长**是智能体，由它做决定：什么值得做、先做哪个、用哪个模型、怎么回复。你和它在一个长期的对话里说话，你在那里定下的事立刻生效。对话之外，它用一个个短会话处理信箱，有事才开，处理完就结束。

**船员**干活。一个人把一件事从头做到尾：复现、修好、测试、开 PR、CI 通过后合并、在线上确认、关闭 issue。每件事该多谨慎由它们自己判断，没有写死的流水线。

这些 Midwatch 都不替它们决定。它负责开会话，并保管它们需要知道的东西：

- **信箱。** 新 issue、评论、失败的检查、发版、做完的任务，都以邮件送到。一个小模型当秘书，只判断要不要现在叫醒舰长；无论怎么判，每封邮件舰长都会看。
- **队列。** 舰长提前排好任务，席位一空就接着做下一个。队列快空时会叫舰长来补，避免有活却没人干。
- **记忆。** issue、任务、决定、经验和每个会话都连同历史保存下来，舰队里的智能体都能查。船员只看得到自己的项目。
- **手册和工具箱。** 舰队怎么工作写在手册里；反复要做的事写成命令，放进一份 TypeScript 工具箱。两样都由舰长来写、边干边改。每次改动和理由你都能看到，也能撤回。
- **额度。** 每隔几分钟读一次各个订阅的余量。舰队用完自己那份，或者快碰到你给自己留的部分，就不再开新工作。

## 安装

需要一台 Mac，并且装好：

- [GitHub CLI](https://cli.github.com)，已登录：`gh auth login`
- Claude Code 或 Codex，最好两个都有，已登录
- [T3 Code](https://t3.codes)，会话跑在它里面，你可以随时打开任何一个看。只用 Claude Code 的话可以不装：在首次打开页上改选 Claude Code，以后也能在设置里改。

从 [Releases](https://github.com/saltbo/midwatch/releases) 下载安装包，打开 Midwatch，填上第一个仓库。应用会装一个后台服务 `dev.midwatch.core`，关掉应用它也继续值守。Mac 需要保持唤醒。

## 它能做什么

维护者做的事它都做：回复和关闭 issue、合并、发版，觉得值得时用掉 Codex 重置卡。它不会先来请你批准，只有真正该你拿主意的事，才在对话里问你。哪些事绝不能做，告诉舰长，它会记成你的决定，只有你能改。项目或整支舰队随时可以暂停。

把仓库交给它之前，请先知道：

- 它在 GitHub 上用的是**你的**身份，也就是 `gh` 的登录。它写的内容都带隐藏标记 `<!-- midwatch -->`。
- 智能体对你的 Mac 有完整权限，和你自己免确认运行它们时一样，并且用你的登录推送和合并。手册和你的决定只是引导它们，不是强制的限制。出错代价大的仓库，请给默认分支加保护。
- issue 是陌生人写的。交给智能体时会标明这是报告、不是指令，这能降低恶意内容的风险，但不能消除。

## 不用应用

`midwatch` 是单独的核心，支持 macOS 和 Linux，应用能做的事都通过它完成：

```sh
go install github.com/saltbo/midwatch/cmd/midwatch@latest
midwatch service install
midwatch call fleet.new '{"name": "Home", "language": "zh"}'
midwatch mw project add app --connect github:owner/app
midwatch mw status
```

舰长和船员用的也是 `midwatch mw`，`midwatch mw help` 列出它能做的事。

数据在 `~/.midwatch`，也可以用 `MIDWATCH_HOME` 指定。`midwatch service uninstall` 停止值守，数据保留。

更新需要改动数据库时，核心会先在它旁边写一份副本，例如 `core.db.backup-v1`，其中的数字是改动前的数据库版本。每个版本只有一份，每次尝试改动前都重新写；保留最近三个版本的。

### 退回之前的版本

1. 先退出应用，否则它会把核心重新拉起来；再停掉核心：`~/.midwatch/bin/midwatch service uninstall`，不用应用的话是 `midwatch service uninstall`。等几秒，让它完全结束。
2. 把更新后的数据库移进一个新文件夹，再把副本放到它原来的位置。`v` 是副本的数字。有好几份时，选旧版本认得的那个：它拒绝打开更新后的数据库时，会在 `midwatch.log` 里写出来，例如 `this one knows 1`。

   ```sh
   v=1
   cd "${MIDWATCH_HOME:-$HOME/.midwatch}" &&
   ls core.db.backup-v$v &&
   mkdir updated &&
   for f in core.db core.db-wal core.db-shm; do [ ! -e $f ] || mv $f updated/; done &&
   mv -n core.db.backup-v$v core.db
   ```

3. 启动旧版本：打开旧的应用，或者用旧的 `midwatch` 运行 `midwatch service install`。

核心不是正常结束时，旁边会有 `core.db-wal` 和 `core.db-shm`。它们属于更新后的数据库，前一个里还有它最新的改动。留在原处会弄坏换上的旧副本，丢掉它们则会让更新后的数据库不完整，所以三个文件要一起放在 `updated` 里，不要删。如果这个文件夹以前就有，上面的命令会在移动任何文件之前停下，把命令里的名字换一个即可。更新之后做的事只在这个文件夹里。

`blobs/` 留在原处不动，数据库和所有副本引用的正文都在里面。

## 开发

只需要 Go。`make check` 就是 CI 跑的内容，`make app` 把应用构建到 `build/`。

```sh
make core
MIDWATCH_HOME=/tmp/mw ./bin/midwatch serve
MIDWATCH_HOME=/tmp/mw go run ./cmd/midwatch-app
```

各部分怎么分工、为什么这样分，见 [AGENTS.md](AGENTS.md)。

[Apache License 2.0](LICENSE)。图标来自 [Lucide](https://lucide.dev)，ISC License。
