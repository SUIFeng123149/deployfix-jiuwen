package main

// acceptTier 声明本验收程序属于哪一档（架构审查 R2，v0.56.124）。
//
// 判据（由 tests/test_acceptance_tiers.py 强制，runner 也读它）：
//
//	hermetic —— 只碰临时目录与进程内假件（允许 loopback 的**临时**端口）；
//	            自动进提交闸门（_scratch/verify_remote.sh 跑这一档）。
//	host     —— 需要真 docker / 真 ssh / 外网闸门 / 预构建产物 / 真起引擎 / 特定平台，
//	            或者**当前是红的**；只在单独跑全量验收时执行。
//
// hermetic 的硬约束（守卫会查）：不得引用 DEPLOYFIX_ACCEPT_ALLOW_*，也不得读
// _scratch/build 或 dist/gobuild —— 出现那三样，它就不再是「任意干净仓库里都能跑」。
//
// 本程序：hermetic（v0.56.128 从 host 升档）—— 全程金标 + 临时目录里的 SQLite，零出网、零子进程。
// 升档理由：那条红是**判据指向了一个已被删掉的文件**（`kb/` 在 v0.56.75 当死重量删了）。
// 改成「用生产建表常量现造一份空库」之后，它验的仍是"生产 schema 能不能被生产只读原语打开并查询"，
// 却不再依赖仓库里恰好躺着一个 `kb.db`。
const acceptTier = "hermetic"
