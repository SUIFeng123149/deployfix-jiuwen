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
// 本程序：host —— 读 `dist/gobuild` 的三件预构建产物（客户端 zip / Setup.exe / 引擎 zip，
// 见 main.go 的 goBuildDir），并真起 `engine serve`；产物没重编时它测的是上一版。
const acceptTier = "host"
