package main

// 前置条件声明（v0.56.129 收尾 · v0.56.122 候选 ① 的统一下半部分）。
//
// 为什么把它从程序内部搬到**声明**里：这些程序缺东西时是「自报 SKIP」——
// 判据没错，但 runner 只有跑完才知道，而且每个程序各写一套措辞（"找不到安装器" /
// "本程序只在 Windows 上有意义"），汇总里只剩一句「自报 SKIP 的：71, 72, 73, winlocal」。
// 声明之后 runner **跑之前**就知道缺什么，tsv 里写的是 `SKIP(缺前置)` + 具体缺哪一样。
//
// token 形状（逗号分隔，由 `_scratch/run_all_acceptance.sh::precondition_missing` 求值）：
//   platform:windows      —— 只在原生 Windows 上跑（WSL 里 runtime.GOOS 仍是 linux）
//   artifact:<glob>       —— 仓库根下要能匹配到该路径（相对路径、支持 * 通配）
//   env:<NAME>            —— 该环境变量必须非空
// 程序内部那层 SKIP **保留**（双保险）：声明写错时它仍然是响亮 SKIP，不会假绿。

const acceptRequires = "platform:windows,artifact:dist/gobuild/*setup*.exe"
