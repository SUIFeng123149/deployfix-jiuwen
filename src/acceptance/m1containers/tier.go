package main

// acceptTier 声明本验收程序属于哪一档（tests/test_acceptance_tiers.py 的判据）。
//
// 本程序：host —— 真 podman / 真 docker save 那两步要真容器运行时；缺前置的项
// 自报 SKIP（不假过），纯逻辑那几段在任何机器上都能跑。
const acceptTier = "host"
