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
// 本程序：host（v0.56.128 仍留 host，但**不再是"当前是红的"**）—— 超时已修：⑤.3 过去直接调
// `Deps.DockerPlan/Detect`（绑生产 runner ⇒ 真跑 docker，机器上 Docker 没起时每次等满 30s，
// 三次叠起来越过 150s）。现在用 `DockerOptions.Runner` 注入假 runner 跑**真实现**，整程序 0.66s。
// 仍留 host 的理由是它的章程本身：它验的是「Windows 安装链在这一台机器上的装配与文案」，
// 含系统路径/注册表口径，不属于「任意干净仓库里都能跑」那一档。
const acceptTier = "host"
