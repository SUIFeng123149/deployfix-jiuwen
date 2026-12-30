# integrations/jiuwen —— 常用动作（POSIX 环境；Windows 无 make 时用 `bash run.sh <动作>`）

.PHONY: help build test criteria parity t3 memory skill report dist all

help:
	@bash run.sh help

build:
	bash run.sh build

test:
	bash run.sh test

criteria:
	bash run.sh criteria

parity:
	bash run.sh parity

t3:
	bash run.sh t3

memory:
	bash run.sh memory

skill:
	bash run.sh skill

report:
	bash run.sh report

# 打 DEMO 包（判据 Q32：zip ≤ 5GB）。排除 .venv / __pycache__ / bin，
# 它们是本机产物 —— 打进包里只会让包变大且与环境绑死。
dist:
	bash run.sh dist

all:
	bash run.sh all
