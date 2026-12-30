"""用 Python 起子进程跑 doctor，避免 MSYS/cmd 的环境变量与编码问题。"""
import os
import subprocess
import sys

env = dict(os.environ)
env["DEPLOYFIX_DOCTOR_ALLOW_NETWORK"] = "1"
env["DEPLOYFIX_LLM_ALLOW_NETWORK"] = "1"
env["DEPLOYFIX_API_KEY"] = os.environ.get("PROBE_KEY", "")
env["DEPLOYFIX_HOME"] = r"D:\deployfix-jiuwen\.ojw-eval-home"
env["PYTHONIOENCODING"] = "utf-8"

proc = subprocess.run([r"dist\gobuild\deployfix.exe", "doctor"],
                      env=env, capture_output=True)
text = proc.stdout.decode("utf-8", "replace")
sys.stdout.buffer.write(text[:1500].encode("utf-8"))
sys.stdout.buffer.write(b"\n--- stderr ---\n")
sys.stdout.buffer.write(proc.stderr.decode("utf-8", "replace")[:400].encode("utf-8"))
