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
// 本程序：host —— 需要 runner **现编**的 CLI（`_scratch/build/35-deployfix`，版本靠 `-ldflags` 注入）：旧产物会让 ⑤.5「agent.version == 真版本」假红 / 假绿。
const acceptTier = "host"
