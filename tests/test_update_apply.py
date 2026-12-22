"""更新应用（自动替换）单测（v0.34.0）：改名换位 + 先验后换 + 失败回滚。

**为什么关键**：这是唯一会**替换用户正在用的程序**的功能。三条纪律必须钉住 ——

1. **先验后换**：新包必须先摊开、跑起来、版本对得上，才允许碰现有安装（坏包不许换废客户端）；
2. **失败回滚**：装新版本失败 / 装出来版本不对 → 必须把旧目录改回来，且如实回报；
3. **运行中也能换**：用"旧目录改名挪走 → 新版本装进原位置"，而不是"先删再装"
   （Windows 上运行中的 exe 与 `_internal/*.pyd` 是锁死的，先删必失败）。
"""

from __future__ import annotations

import json
import zipfile
from pathlib import Path

import pytest

from deployfix import client_installer as ci
from deployfix import release as rel


def _payload(directory: Path, *, version: str, marker: str = "") -> Path:
    """造一个"像客户端产物"的目录（含可执行文件）。

    假可执行文件要**能满足安装器的装后自检**：`version` 打印带 `DeployFix` 的版本行，
    `templates --json` 打印 ≥2 条模板的 JSON（`_looks_like_templates` 的判据）——
    否则更新流程会（正确地）判定"新包不健康"并回滚，测试就测不到成功路径了。
    """
    root = directory / f"payload-{version}" / "DeployFix"
    (root / "_internal").mkdir(parents=True, exist_ok=True)
    (root / "_internal" / "data.bin").write_text(marker or f"v{version}", encoding="utf-8")
    exe = root / "DeployFix"
    exe.write_text(
        "#!/bin/sh\n"
        "case \"$1\" in\n"
        f"  version) echo '妙手（DeployFix）v{version}' ;;\n"
        "  templates) echo '[{\"key\": \"redis\", \"title\": \"Redis\"}, "
        "{\"key\": \"nginx\", \"title\": \"Nginx\"}]' ;;\n"
        f"  *) echo 'v{version}' ;;\n"
        "esac\n", encoding="utf-8")
    exe.chmod(0o755)
    (root / "client-bundle.json").write_text(
        json.dumps({"schema": 1, "version": version, "platform": "test"}), encoding="utf-8")
    return root


def _zip(payload: Path, target: Path) -> Path:
    with zipfile.ZipFile(target, "w") as zf:
        for item in sorted(payload.rglob("*")):
            if item.is_file():
                zf.write(item, item.relative_to(payload.parent))
    return target


@pytest.fixture
def installed(tmp_path: Path) -> Path:
    """先"装好"一个 1.0.0 的客户端（用真安装器）。"""
    root = tmp_path / "install"
    ci.install(_payload(tmp_path, version="1.0.0"), root=root, verify=False)
    return root


# ── 正常路径：真的换过去了 ────────────────────────────────────────────────

def test_apply_update_swaps_version(tmp_path: Path, installed: Path):
    package = _zip(_payload(tmp_path, version="2.0.0", marker="new"), tmp_path / "u.zip")
    result = rel.apply_update(package, root=installed)
    assert result.ok, result.error
    assert (result.version_before, result.version_after) == ("1.0.0", "2.0.0")
    assert ci.status(installed)["version"] == "2.0.0"
    # 新载荷真的铺开了（不只是清单改了）
    data = next((installed / "app").rglob("data.bin"))
    assert data.read_text(encoding="utf-8") == "new"
    assert any("已更新到 2.0.0" in step for step in result.steps)


def test_apply_update_cleans_old_dir(tmp_path: Path, installed: Path):
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")
    rel.apply_update(package, root=installed)
    leftovers = [p.name for p in installed.glob("app.old-*")]
    assert leftovers == [], "没有进程占着时，旧目录应当被清掉"


def test_apply_update_when_already_latest_is_noop(tmp_path: Path, installed: Path):
    package = _zip(_payload(tmp_path, version="1.0.0"), tmp_path / "u.zip")
    result = rel.apply_update(package, root=installed)
    assert result.ok and result.version_before == result.version_after == "1.0.0"
    assert any("已经是最新" in step for step in result.steps)


def test_apply_update_keeps_running_instance_working(tmp_path: Path, installed: Path):
    """**运行中也能换**：旧目录被**改名**而不是删除 —— 模拟"运行中的实例还占着旧目录"
    （在旧目录里放一个打开的文件句柄，POSIX 上删不掉目录内容时 `_cleanup_backups` 会留着它）。
    """
    old_app = installed / "app"
    handle = (old_app / "DeployFix" / "DeployFix").open("rb")   # 模拟运行中的实例占着文件
    try:
        package = _zip(_payload(tmp_path, version="3.0.0"), tmp_path / "u.zip")
        result = rel.apply_update(package, root=installed)
        assert result.ok, result.error
        assert ci.status(installed)["version"] == "3.0.0"
        assert (old_app / "DeployFix" / "DeployFix").exists(), "旧文件还在（句柄没断）"
    finally:
        handle.close()


# ── 拒绝路径：坏包不许碰现有安装 ──────────────────────────────────────────

def test_apply_update_rejects_version_mismatch_before_touching_install(tmp_path: Path,
                                                                      installed: Path):
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")
    result = rel.apply_update(package, root=installed, expect_version="9.9.9")
    assert result.ok is False and "与期望" in result.error
    assert ci.status(installed)["version"] == "1.0.0", "**放弃时要原封不动**"
    assert not list(installed.glob("app.old-*")), "连挪都没挪"


def test_apply_update_rejects_broken_package(tmp_path: Path, installed: Path):
    broken = tmp_path / "broken.zip"
    broken.write_text("not a zip", encoding="utf-8")
    result = rel.apply_update(broken, root=installed)
    assert result.ok is False and "打不开" in result.error
    assert ci.status(installed)["version"] == "1.0.0"


def test_apply_update_rejects_package_without_exe(tmp_path: Path, installed: Path):
    empty = tmp_path / "empty"
    empty.mkdir()
    (empty / "readme.txt").write_text("x", encoding="utf-8")
    result = rel.apply_update(empty, root=installed)
    assert result.ok is False and "没有可执行文件" in result.error
    assert ci.status(installed)["version"] == "1.0.0"


def test_apply_update_without_install_says_what_to_do(tmp_path: Path):
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")
    result = rel.apply_update(package, root=tmp_path / "nothing-here")
    assert result.ok is False and "install-client" in result.error


# ── 回滚：装新版本失败 → 旧目录改回来 ─────────────────────────────────────

def test_apply_update_rolls_back_when_install_fails(tmp_path: Path, installed: Path):
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")

    def boom(*_a, **_k):
        raise ci.ClientInstallError("模拟：写文件失败")

    result = rel.apply_update(package, root=installed, installer=boom)
    assert result.ok is False and "已回滚" in result.error
    assert ci.status(installed)["version"] == "1.0.0", "回滚后必须还是旧版本"
    assert not list(installed.glob("app.old-*")), "旧目录已改回原名"


def test_apply_update_rolls_back_when_installed_version_wrong(tmp_path: Path, installed: Path):
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")

    class _FakeResult:
        version = "7.7.7"                                  # 装出来跟包里说的不一样

        def __init__(self) -> None:
            self.root = installed

    result = rel.apply_update(package, root=installed, installer=lambda *_a, **_k: _FakeResult(),
                              expect_version="2.0.0")
    assert result.ok is False and "已回滚" in result.error
    assert ci.status(installed)["version"] == "1.0.0"


# ── 序列化与摘要（CLI / 壳要读） ──────────────────────────────────────────

def test_result_summary_and_dict(tmp_path: Path, installed: Path):
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")
    result = rel.apply_update(package, root=installed)
    assert "1.0.0 → 2.0.0" in result.summary()
    payload = result.to_dict()
    assert set(payload) == {"package", "root", "applied", "ok", "version_before",
                            "version_after", "cleaned", "steps", "error", "pending",
                            "delegate"}
    assert payload["ok"] is True and payload["version_after"] == "2.0.0"
    failed = rel.UpdateApplyResult(error="x")
    assert "✗" in failed.summary() and failed.ok is False


# ── Windows：装不动时准备「退出后自动替换」（v0.34.0 真机事实） ────────────

def test_locked_install_prepares_deferred_script(tmp_path: Path, installed: Path,
                                                 monkeypatch: pytest.MonkeyPatch):
    """客户端开着时目录级改名会被拒（Windows 真机 `WinError 5`）：
    这时**不许**硬来 —— 现有安装原样不动，改为准备好"退出后自动替换"的脚本。
    """
    package = _zip(_payload(tmp_path, version="2.0.0", marker="new"), tmp_path / "u.zip")
    monkeypatch.setattr(rel, "_deferred_supported", lambda: True)

    real_rename = Path.rename

    def locked(self: Path, target):                       # 只挡住"挪旧安装目录"这一下
        if self.name == "app":
            raise PermissionError(5, "拒绝访问。")
        return real_rename(self, target)

    monkeypatch.setattr(Path, "rename", locked)
    result = rel.apply_update(package, root=installed)
    monkeypatch.undo()

    assert result.ok is False and result.applied is False
    assert result.pending, "必须准备好延迟替换脚本"
    script = Path(result.pending)
    assert script.name == "apply.cmd" and script.is_file()
    assert script.parent.name == ".update" and script.parent.parent == installed
    # 现有安装一动没动：还是旧版本、没有 app.old-*
    assert ci.status(installed)["version"] == "1.0.0"
    assert not list(installed.glob("app.old-*"))
    # 新包已经被搬进 .update/payload（脚本要用它当"不在被锁目录里"的执行者）
    assert (script.parent / "payload").is_dir()
    assert rel._find_artifact_exe(script.parent / "payload") is not None


def test_deferred_script_is_ascii_and_waits_for_exit(tmp_path: Path, installed: Path):
    """脚本必须是**纯 ASCII**（cmd.exe 按代码页逐字节读，UTF-8 中文会乱码），
    且必须先等 `DeployFix.exe` 全退出、再调新产物做替换。
    """
    staging = Path(tmp_path / "stage")
    staging.mkdir()
    (staging / "DeployFix").mkdir()
    (staging / "DeployFix" / "DeployFix").write_text("#!/bin/sh\n", encoding="utf-8")
    script = rel._prepare_deferred_apply(installed, staging)
    assert script is not None
    raw = script.read_bytes()
    assert all(b < 128 for b in raw), "apply.cmd 必须是纯 ASCII"
    text = raw.decode("ascii")
    assert "tasklist" in text and ":wait" in text, "必须先等进程退出"
    assert "update --from" in text and "--root" in text
    assert "payload" in text


def test_successful_apply_cleans_pending_dir(tmp_path: Path, installed: Path):
    """上次准备过、这次换成功了 → `.update` 顺手清掉（不留垃圾）。"""
    pending = installed / ".update"
    (pending / "payload").mkdir(parents=True)
    (pending / "apply.cmd").write_text("@echo off\n", encoding="ascii")
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")
    result = rel.apply_update(package, root=installed)
    assert result.ok and not pending.exists()
    assert any(".update" in step for step in result.steps)


def test_deferred_run_keeps_its_own_update_dir(tmp_path: Path, installed: Path):
    """由 `.update\\payload` 自己发起的替换 → **不许**删那个目录（脚本正在里面跑）。"""
    pending = installed / ".update"
    _payload(pending / "payload", version="2.0.0", marker="new")
    script = pending / "apply.cmd"
    script.write_text("@echo off\n", encoding="ascii")
    result = rel.apply_update(pending / "payload", root=installed)
    assert result.ok, result.error
    assert script.is_file(), ".update 不能在被脚本使用时删掉"
    assert any(".update" in step for step in result.steps)


def test_apply_from_artifact_directory(tmp_path: Path, installed: Path):
    """`--from <产物目录本身>`（不是装着它的父目录）也要能装对位置。

    真机验收挖出来的：目录源以前是**平铺**进 staging 的，而 `client_installer.install`
    的约定是"父目录 + 产物目录"，于是 exe 被记成 `app/<临时目录名>/DeployFix`，
    一路走到**装后自检**才失败（"找不到已安装的程序"），报错完全指不到病因。
    """
    payload = _payload(tmp_path / "somewhere", version="2.0.0", marker="new")
    assert (payload / "DeployFix").is_file()                 # 目录本身就是产物目录
    result = rel.apply_update(payload, root=installed)
    assert result.ok, result.error
    assert (installed / "app" / "DeployFix" / "DeployFix").is_file()
    assert ci.status(installed)["version"] == "2.0.0"


# ── "不要连备份一起清掉"：install 默认会 rmtree 整个根目录（真机跑真实安装路径才发现）──

def test_apply_does_not_wipe_root(tmp_path: Path, installed: Path):
    """替换时**不许清空安装根目录**：根目录下的无关文件与刚让位的备份都得活着。

    默认的 `ci.install` 会先 `rmtree(root)` 再铺 —— 那会把更新器刚改名让位的
    `app.old-*` 一起删掉，**回滚就成了空话**。所以更新器改用 `keep_root=True`。
    """
    marker = installed / "用户放的东西.txt"
    marker.write_text("别删我", encoding="utf-8")
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")
    seen: dict = {}

    def spy(staging, **kwargs):
        seen.update(kwargs)
        return ci.install(staging, **kwargs)

    result = rel.apply_update(package, root=installed, installer=spy)
    assert result.ok, result.error
    assert seen.get("keep_root") is True, "更新器必须要求安装器保留根目录"
    assert marker.read_text(encoding="utf-8") == "别删我"


def test_install_keep_root_refuses_when_app_still_there(tmp_path: Path, installed: Path):
    """`keep_root` 自己也要挡一手：`app/` 还在就装 = 两代文件混在一起。"""
    with pytest.raises(ci.ClientInstallError):
        ci.install(_payload(tmp_path, version="2.0.0"), root=installed, force=True,
                   verify=False, keep_root=True)


def test_rollback_after_real_install_restores_everything(tmp_path: Path, installed: Path):
    """回滚要在**真走过一次安装之后**仍然有效：旧目录改回来、清单也改回旧版本。

    （先前只测了"安装器立刻抛异常"和"装出别的版本"两种注入式失败，
    它们都绕过真实安装路径 —— 而真实路径正是会 rmtree 根目录的那条。）
    """
    package = _zip(_payload(tmp_path, version="2.0.0"), tmp_path / "u.zip")

    def install_then_boom(staging, **kwargs):
        ci.install(staging, **kwargs)                     # 真的装一遍（清单会被改写成 2.0.0）
        raise RuntimeError("装完才炸（模拟被打断）")

    result = rel.apply_update(package, root=installed, installer=install_then_boom)
    assert result.ok is False and "已回滚" in result.error
    assert ci.status(installed)["version"] == "1.0.0", "清单必须被改回旧版本"
    assert not list(installed.glob("app.old-*")), "旧目录已改回原名"
    data = next((installed / "app").rglob("data.bin"))
    assert data.read_text(encoding="utf-8") == "v1.0.0", "改回来的必须是旧载荷"


# ── CLI：`--root` 决定"当前版本"按谁算（v0.34.0 真机验收挖出来的） ──────────

def test_update_root_baselines_on_target_install(installed: Path,
                                                 monkeypatch: pytest.MonkeyPatch):
    """`update --root <旧安装>` 必须拿**目标安装的版本**去比清单，不是拿跑命令的这个二进制。

    真机上的原样复现：装的是 v0.33.0（还没有 `--apply`），拿新客户端指过去升级 ——
    按二进制自己的版本比，清单里的新版本会被判成"我已是最新"，
    **命令什么都不做还退出 0**，用户以为升级过了。
    """
    from typer.testing import CliRunner

    from deployfix.cli import main as cli

    seen: dict = {}

    def fake_check(config, **kw):
        seen.update(kw)
        return rel.UpdateInfo(current=str(kw.get("current") or ""), available="9.9.9",
                              url="https://dl.example.com/p.zip", platform="linux-x86_64")

    monkeypatch.setattr(cli, "load_config",
                        lambda: {"update": {"manifest_url": "https://dl.example.com/v.json"}})
    monkeypatch.setattr(rel, "check_update", fake_check)
    result = CliRunner().invoke(cli.app, ["update", "--force", "--json", "--root",
                                         str(installed)])
    assert result.exit_code == 0, result.output
    assert seen.get("current") == "1.0.0", "当前版本要取自 --root 那份安装，不是本进程的版本"
    assert "9.9.9" in result.output


def test_update_without_root_uses_own_version(installed: Path,
                                              monkeypatch: pytest.MonkeyPatch):
    """不给 `--root` 时维持原语义：**不指定**当前版本，交给 `check_update` 用自己的版本。"""
    from typer.testing import CliRunner

    from deployfix.cli import main as cli

    seen: dict = {}

    def fake_check(config, **kw):
        seen.update(kw)
        return rel.UpdateInfo(current=str(kw.get("current") or ""), available="9.9.9")

    monkeypatch.setattr(cli, "load_config",
                        lambda: {"update": {"manifest_url": "https://dl.example.com/v.json"}})
    monkeypatch.setattr(rel, "check_update", fake_check)
    result = CliRunner().invoke(cli.app, ["update", "--force"])
    assert result.exit_code == 0, result.output
    # 空串 = "我没意见"，`check_update` 内部再回落到 `__version__`（test_release 有覆盖）
    assert seen.get("current") == ""
