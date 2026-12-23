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
// 本程序：hermetic（v0.56.128 从 host 升档）—— 全程只读金标 + 进程内假件，零出网、零子进程。
// 升档理由：⑧.1 那条红是**判据写错了**（`verify_probe` 在「无观测目标」时回 `ok=false` 才是契约，
// 金标 `vs_no_targets` 冻的就是它），订正后整程序 0.2 秒跑完、无任何环境依赖。
const acceptTier = "hermetic"
