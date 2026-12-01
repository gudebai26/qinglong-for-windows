import os
import re
import subprocess
import json
import shlex
import shutil
import tempfile
import builtins
import sys
import env
import signal
from client import Client
import importlib.util


# Channels the panel injects (see internal/service/notify_env.go). One of these
# being set means the operator expects notifications, so a missing HTTP client
# is worth a warning.
_NOTIFY_ENV_HINTS = (
    "PUSH_PLUS_TOKEN", "PUSH_KEY", "BARK_PUSH", "WEBHOOK_URL", "TG_BOT_TOKEN",
    "DD_BOT_TOKEN", "FSKEY", "QYWX_KEY", "QYWX_AM", "GOTIFY_URL", "PUSHME_KEY",
    "WXPUSHER_APP_TOKEN", "SMTP_EMAIL", "SMTP_SERVER", "CHAT_URL", "NTFY_URL",
)


def _ql_bootstrap_requests():
    """让 `import requests` 在只装了 curl_cffi 的解释器里也能成功。

    data/scripts/notify.py（以及多数仓库脚本自带的 notify.py）在模块顶层
    `import requests`。用 curl_cffi 跑爬虫的机器往往没有 requests，于是
    `import notify` 直接抛 ImportError，脚本里的
    `except ImportError: 用只打印的假通知器` 会把通知悄悄吞掉。
    curl_cffi.requests 对通知用到的 post/get/Session 是兼容的，先顶上。
    """
    if importlib.util.find_spec("requests") is not None:
        return
    try:
        from curl_cffi import requests as compat
    except Exception:
        # Only speak up when a channel is actually configured; a panel that
        # never sends notifications would otherwise warn on every Python task.
        if any(os.environ.get(key) for key in _NOTIFY_ENV_HINTS):
            print("[!] 缺少 requests 模块，脚本通知无法发送：pip install requests")
        return
    sys.modules.setdefault("requests", compat)
    exceptions = getattr(compat, "exceptions", None)
    if exceptions is not None:
        sys.modules.setdefault("requests.exceptions", exceptions)


def _ql_check_notify_module():
    """把“通知模块不存在”说出来，而不是让脚本静默降级成只打印。"""
    try:
        spec = importlib.util.find_spec("notify")
    except Exception:
        spec = None
    if spec is None:
        print("[!] 未找到 notify 模块：data/scripts/notify.py 不存在，脚本通知会退化为只打印")


_ql_bootstrap_requests()
_ql_check_notify_module()

# cmd.exe hands Python the OEM code page (cp936 on a Chinese Windows). The
# error reports below start with a Nerd Font glyph that cp936 cannot encode, and
# the UnicodeEncodeError used to abort the whole preload - every Python task
# then ran without QLAPI. Switch the streams to UTF-8 once; the panel's log
# files expect UTF-8 anyway (PYTHONIOENCODING is set the same way for tasks).
for _stream in (sys.stdout, sys.stderr):
    try:
        _stream.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass


def try_parse_int(value):
    try:
        return int(value)
    except ValueError:
        return None


def expand_range(range_str, max_value):
    temp_range_str = (
        range_str.strip()
        .replace("-max", f"-{max_value}")
        .replace("max-", f"{max_value}-")
    )

    result = []
    for part in temp_range_str.split(" "):
        range_match = re.match(r"^(\d+)([-~_])(\d+)$", part)
        if range_match:
            start, _, end = map(try_parse_int, range_match.groups())
            step = 1 if start < end else -1
            result.extend(range(start, end + step, step))
        else:
            result.append(int(part))

    return result


def run():
    try:
        prev_pythonpath = os.getenv("PREV_PYTHONPATH", "")
        os.environ["PYTHONPATH"] = prev_pythonpath

        split_str = "__sitecustomize__"
        file_name = sys.argv[0].replace(f"{os.getenv('dir_scripts')}/", "")
        
        # 创建临时文件路径
        temp_file = os.path.join(tempfile.gettempdir(), f"ql-env-{os.getpid()}.json").replace(os.sep, "/")
        
        # 构建命令数组：整条命令作为单个 argv 交给 bash，只做一次 shell 解析，
        # 因此路径用 shlex.quote 处理一次即可（含空格的 QL_DIR 不会再被截断）。
        commands = [
            f'source {shlex.quote(os.getenv("file_task_before") or "")} {shlex.quote(file_name)}'
        ]
        
        task_before = os.getenv("task_before")
        if task_before:
            escaped_task_before = task_before.replace("'", "'\\''")
            commands.append(f"eval '{escaped_task_before}'")
            print("Executing before command\n" if os.environ.get("QL_LANG") == "en" else "执行前置命令\n")
            
        commands.append(f"echo -e '{split_str}'")
        
        # 用当前解释器而不是 PATH 里的 python3：Windows 上 Python 常常只从注册表
        # 解析到（安装包默认不写 PATH），写死 python3 会让每个任务都多出两行
        # "python3: command not found"。反斜杠转成正斜杠，bash 才不会吞掉。
        python_exe = (sys.executable or "python3").replace("\\", "/")
        python_cmd = (
            f"{shlex.quote(python_exe)} -c 'import os,json; f=open(\"{temp_file}\",\"w\"); "
            "json.dump(dict(os.environ),f); f.close()'"
        )
        commands.append(python_cmd)
        
        command = " && ".join(cmd for cmd in commands if cmd)
        shell = os.environ.get("QL_SHELL") or "bash"

        # Plain Windows without Git has no bash at all. The before hook is a
        # shell script, so skip it quietly: Node cannot even start a task there,
        # and printing "WinError 2" into every log only hides the script output.
        if shutil.which(shell) is None:
            return

        res = subprocess.check_output([shell, "-c", command], encoding="utf-8")
        output = res.split(split_str)[0]

        try:
            with open(temp_file, 'r') as f:
                env_json = json.loads(f.read())

            for key, value in env_json.items():
                os.environ[key] = value

            os.unlink(temp_file)
        except Exception as json_error:
            print(f"[!] Failed to parse environment variables: {json_error}")
            try:
                os.unlink(temp_file)
            except:
                pass

        if len(output) > 0:
            print(output)
        if task_before:
            print("Before command finished\n" if os.environ.get("QL_LANG") == "en" else "执行前置命令结束\n")

    except subprocess.CalledProcessError as error:
        print(f"[!] run task before error: {error}")
        if task_before:
            print("Before command finished\n" if os.environ.get("QL_LANG") == "en" else "执行前置命令结束\n")
    except OSError as error:
        error_message = str(error)
        if "Argument list too long" not in error_message:
            print(f"[!] run task before error: {error}")
        # else:
            # environment variable is too large
        if task_before:
            print("Before command finished\n" if os.environ.get("QL_LANG") == "en" else "执行前置命令结束\n")
    except Exception as error:
        print(f"[!] run task before error: {error}")
        if task_before:
            print("Before command finished\n" if os.environ.get("QL_LANG") == "en" else "执行前置命令结束\n")

    # The before-hook module is optional: a panel that never created
    # data/config/task_before.py must not lose QLAPI over a missing import.
    try:
        import task_before
    except ImportError:
        pass

    env_param = os.getenv("envParam")
    num_param = os.getenv("numParam")

    if env_param and num_param:
        array = (os.getenv(env_param) or "").split("&")
        run_arr = expand_range(num_param, len(array))
        array_run = [array[i - 1] for i in run_arr if i - 1 < len(array) and i > 0]
        env_str = "&".join(array_run)
        os.environ[env_param] = env_str


def handle_sigterm(signum, frame):
    sys.exit(15)


try:
    signal.signal(signal.SIGTERM, handle_sigterm)

    run()

    class BaseApi(Client):
        def notify(self, *args, **kwargs):
            # Most scripts never send a notification. Python caches this
            # module after the first call, including its channel dependencies.
            from __ql_notify__ import send

            return send(*args, **kwargs)

    QLAPI = BaseApi()
    builtins.QLAPI = QLAPI
except Exception as error:
    print(f"run builtin code error: {error}\n")
