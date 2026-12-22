"""设置项"保存 → 读回 → 还原"逐项回归（v0.56.32）。

用户要求：「检查一下现在的设置页面的配置项是否能成功保存并且修改都可以正常生效」。

2026-09 实测结论（本文件固化它）：**35 项里 34 项通过**，唯一跳过的是 `llm.providers`
（结构性项，界面上有专门的编辑器与服务端校验，单独测）。

这条测试的价值：过去真出过"界面保存了但没落盘"的 bug（v0.50.0 的 providers 采集、v0.56.16 的
新机器无 config.toml）——现在每一项的写入-读回都被钉住，回归会立刻暴露。
"""

from __future__ import annotations

import pytest
from fastapi.testclient import TestClient

from deployfix import settings as settings_mod
from deployfix.web.app import create_app

TOKEN_HEADER = "X-DeployFix-Token"


def _items(client: TestClient, headers: dict) -> dict:
    body = client.get("/api/v1/settings", headers=headers).json()
    flat: dict = {}
    for group in body.get("groups", []):
        for item in group.get("items", []):
            flat[item["path"]] = item
    return flat


def _spec() -> list[dict]:
    return [item for group in settings_mod.snapshot().get("groups", [])
            for item in group.get("items", [])]


def _different(item: dict):
    """给一个合法但与现状不同的值；拿不到就返回 None（跳过）。"""
    kind, cur = item.get("kind"), item.get("value")
    if kind == "bool":
        return not bool(cur)
    if kind in ("int", "float"):
        lo, hi = item.get("minimum"), item.get("maximum")
        base = int(cur or 0) + 1
        if lo is not None and base < int(lo):
            base = int(lo)
        if hi is not None and base > int(hi):
            base = int(hi) - 1 if (lo is None or int(hi) - 1 >= int(lo)) else int(lo)
        return base if base != cur else None
    if kind == "choice":
        others = [c for c in (item.get("choices") or []) if c != cur]
        return others[0] if others else None
    if kind == "list":
        return list(cur or []) + ["audit.example.com"]
    if kind == "str":
        text = str(cur or "")
        return (text + "-audit") if text else "audit-value"
    return None


@pytest.fixture
def client(tmp_path, monkeypatch) -> TestClient:
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    return TestClient(create_app())


def test_every_setting_saves_and_reads_back(client: TestClient):
    """逐项：写一个新值 → 读回一致 → 还原原值（**绝不在用户的真实 HOME 上跑**：用 tmp_path）。"""
    import deployfix.engine as engine_mod

    headers = {TOKEN_HEADER: engine_mod.write_token()}
    spec = _spec()
    assert len(spec) >= 30, f"spec 项数异常：{len(spec)}"

    failures: list[str] = []
    checked = 0
    for item in spec:
        path = item["path"]
        if item.get("kind") == "providers":        # 结构性项，单独测
            continue
        want = _different(item)
        if want is None:
            continue
        checked += 1
        r = client.patch("/api/v1/settings", headers=headers,
                         json={"items": [{"path": path, "value": want}]})
        if r.status_code != 200:
            failures.append(f"{path}: 写入失败 HTTP {r.status_code} {r.text[:80]}")
            continue
        back = _items(client, headers).get(path, {}).get("value")
        if back != want:
            failures.append(f"{path}: 写入 {want!r} 但读回 {back!r}")
        # 还原
        client.patch("/api/v1/settings", headers=headers,
                     json={"items": [{"path": path, "value": item.get("value")}]})
        restored = _items(client, headers).get(path, {}).get("value")
        if restored != item.get("value"):
            failures.append(f"{path}: 原值未还原（{item.get('value')!r} → {restored!r}）")

    assert checked >= 30, f"实际只检查了 {checked} 项"
    assert not failures, "设置项保存/读回异常：\n" + "\n".join(failures)


def test_list_setting_keeps_multiple_ordered_values(client: TestClient):
    """list 类型（如容器镜像加速源）要能存**多个、保序** —— 用户报的"只显示一个"。"""
    import deployfix.engine as engine_mod

    headers = {TOKEN_HEADER: engine_mod.write_token()}
    want = ["docker.m.daocloud.io", "docker.1ms.run", "mirror.example.com"]
    r = client.patch("/api/v1/settings", headers=headers,
                     json={"items": [{"path": "mirror.container_registries", "value": want}]})
    assert r.status_code == 200, r.text
    back = _items(client, headers)["mirror.container_registries"]["value"]
    assert back == want, f"多值/顺序没保住：{back!r}"
