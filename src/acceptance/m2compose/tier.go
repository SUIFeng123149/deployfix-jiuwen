package main

// acceptTier 声明本验收程序属于哪一档（tests/test_acceptance_tiers.py 的判据）。
//
// 本程序：hermetic —— 只在 os.MkdirTemp 造的临时目录里写 compose 文件，然后走
// internal/compose 的**真发现实现**（os.Stat + os.ReadFile + 真 pyyaml）与两个真应用层
// （verify / deployed）的 argv/env 纯函数。**不起子进程、不出网、不碰用户目录。**
const acceptTier = "hermetic"
