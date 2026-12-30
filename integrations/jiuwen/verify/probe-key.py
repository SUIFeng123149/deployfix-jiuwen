"""从 Mistral 的可用模型里挑几个候选（看能力与价格）。"""
import json
import os
import urllib.request

KEY = os.environ.get("PROBE_KEY", "")
req = urllib.request.Request("https://api.mistral.ai/v1/models",
                             headers={"Authorization": f"Bearer {KEY}"})
with urllib.request.urlopen(req, timeout=30) as r:
    data = json.loads(r.read().decode())

for m in sorted(data.get("data", []), key=lambda x: x.get("id", "")):
    mid = m.get("id", "")
    if any(k in mid for k in ("large", "medium", "small", "codestral", "magistral", "devstral", "ministral")):
        print(f"{mid:34s} ctx={m.get('max_context_length', '?'):>8} "
              f"tools={'yes' if 'tools' in (m.get('capabilities') or {}) or m.get('capabilities', {}).get('function_calling') else '?'}")
