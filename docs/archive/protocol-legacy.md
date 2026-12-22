# 归档：`protocol.md` 的逐帧实录（核对版本 v0.13.0）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/protocol.md` ｜ 现行文档：[`docs/protocol.md`](../protocol.md)（+ [`docs/web-api.md`](../web-api.md)）
> 归档原因：这一节自称"真实运行，非示意"，但录的是 **v0.13.0 当时**那台机器的一次运行 —— 握手与能力表里的 `agent.version` / `engine.version` 是 `0.12.0`、`hello` 在正文里写的是 `deployfix-cli/0.13.0`、`kb.cases` 是 `292`、`container.version` 是 `29.7.2`，这些**都不是现在的事实**（版本号读取自构建版本，KB 案例数随 `~/.deployfix` 变）。读者会把它当"现在跑出来就长这样"，所以整节移出活文档。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。协议**格式本身没变** —— `PROTOCOL_VERSION` 仍是 `1`（`internal/protocol/protocol.go`），§4 的方法表与 `internal/agentstdio/constants.go` 的九条方法逐条一致，这些留在活文档里。
> 整理口径：以下正文**逐字**取自整理前的 `docs/protocol.md` §8（只去了原来的 `## 8.` 编号）。

---

逐帧实录（真实运行，非示意）

`tests/test_agent_stdio.py` 覆盖了同样的流程（假 worker，不联网）；下面是用
`python -c "from deployfix.agent_stdio import run_stdio_agent; ..."` 起子进程、
父进程用管道驱动的实际输出（长能力表已截断）。

```text
→ {"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":"deployfix-cli/0.13.0"}}
← {"jsonrpc": "2.0", "id": 1, "result": {"protocol": 1, "agent": {"name": "agent",
     "version": "0.12.0", "pid": 8078}, "capabilities": {"protocol": 1,
     "engine": {"version": "0.12.0", "pid": 8078, "started_at": "2026-09-10T07:26:46Z",
                "home": "/home/suifeng/.deployfix", "api": "v1"},
     "host": {"os": "linux", "distro": "Ubuntu 22.04", "arch": "x86_64", "is_wsl": true,
              "kernel": "6.18.33.2-microsoft-standard-WSL2", "shell": "bash",
              "python": "3.10.12", "elevation": "denied"},
     "container": {"backend": "docker", "version": "29.7.2", "compose": "5.4.0",
                   "daemon": true, "remote": false, "candidates": [ ... ]},
     "forms": {"compose": true, "dockerfile": true, "local": true, "script": true,
               "systemd": true, "helm": false, "k8s": true},
     "toolchains": { ... }, "llm": {"providers": [ ... ], "local_ollama": true, "key_env": false},
     "kb": {"mode": "vector", "vector": true, "cases": 292},
     "capabilities_missing": [ ... ], "client": "deployfix-cli/0.13.0"}}}

→ {"jsonrpc":"2.0","id":2,"method":"ping","params":{}}
← {"jsonrpc": "2.0", "id": 2, "result": {"pong": true, "ts": 1789025209.715877}}

→ {半帧不是JSON
← {"jsonrpc": "2.0", "id": null, "error": {"code": -32700,
     "message": "帧无法解析: JSON 解析失败: Expecting property name enclosed in double quotes: line 1 column 2 (char 1)",
     "data": {"kind": "protocol"}}}

→ {"jsonrpc":"2.0","id":3,"method":"session.start","params":{"location":"/mnt/d/.new_project/deployfix/__no_such_dir__"}}
← {"jsonrpc": "2.0", "id": 3, "result": {"session_id": "s6922708e96", "intent": "",
     "location": "/mnt/d/.new_project/deployfix/__no_such_dir__", "mission": ""}}

→ {"jsonrpc":"2.0","id":4,"method":"session.list","params":{"limit":2}}
← {"jsonrpc": "2.0", "id": 4, "result": {"sessions": [
     {"id": "s9c32ff088e", "state": "HARVEST", "created_at": "2026-09-09T04:35:39+00:00",
      "summary": null, "project_root": "/home/suifeng/deployfix-workspace/kafka"},
     {"id": "s4776883614", "state": "ESCALATE", "created_at": "2026-09-09T01:22:58+00:00",
      "summary": null, "project_root": "/home/suifeng/deployfix-workspace/kafka"}],
     "limit": 2, "count": 2}}

--- 子进程退出码: 0
```

一个"部署托底"会话的完整来回（示意，`...` 表示省略的事件）：

```text
→ {"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1}}
← {"jsonrpc":"2.0","id":1,"result":{"protocol":1,"agent":{...},"capabilities":{...}}}
→ {"jsonrpc":"2.0","id":2,"method":"session.start",
   "params":{"text":"把 https://github.com/a/b 部署起来","auto_deploy":true}}
← {"jsonrpc":"2.0","id":2,"result":{"session_id":"sabc123","intent":"deploy",
                                    "location":"https://github.com/a/b","mission":"bringup"}}
← {"jsonrpc":"2.0","method":"event","params":{"session_id":"sabc123","seq":1,
     "type":"project_ready","payload":{"project_root":"/home/u/ws/b","stack":"java-maven",...}}}
← {"jsonrpc":"2.0","method":"event","params":{"session_id":"sabc123","seq":2,
     "type":"selfcheck_report","payload":{"blocked":false,"summary":"✔ 5 通过 / ⚠ 1 警告","..." : "..."}}}
← {"jsonrpc":"2.0","method":"event","params":{"session_id":"sabc123","seq":3,
     "type":"tool_call","payload":{"tool":"shell","cmd":"docker compose up -d","tool_index":1}}}
← {"jsonrpc":"2.0","method":"approval.request","params":{"session_id":"sabc123","request_id":"a1",
     "tier":2,"kind":"command","detail":"执行 docker compose up -d"}}
→ {"jsonrpc":"2.0","id":3,"method":"approval.resolve",
   "params":{"session_id":"sabc123","request_id":"a1","allow":true}}
← {"jsonrpc":"2.0","id":3,"result":{"resolved":true}}
← {"jsonrpc":"2.0","method":"event","params":{"session_id":"sabc123","seq":4,
     "type":"approval_result","payload":{"req_id":"a1","approved":true}}}
← {"jsonrpc":"2.0","method":"event","params":{"session_id":"sabc123","seq":5,
     "type":"session_done","payload":{"state":"SUCCESS","summary":"部署完成，健康检查通过",
                                      "iterations":4,"tool_calls":9}}}
```

断线补发：

```text
（客户端在 seq=3 后掉线，重连后）
→ {"jsonrpc":"2.0","id":9,"method":"session.replay","params":{"session_id":"sabc123","since_seq":3}}
← {"jsonrpc":"2.0","id":9,"result":{"events":[{"seq":4,"type":"approval_result","payload":{...}},
                                               {"seq":5,"type":"session_done","payload":{...}}],
                                    "since_seq":3,"buffered":5}}
```
