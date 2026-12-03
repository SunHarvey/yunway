#!/usr/bin/env bash
# 在 Mac / Linux 上检查云栈客户端，不需要 Windows：
#   1. 编译检查：按 .NET Framework 4.8 编译客户端全部源码（远程桌面控件用 CompileCheck/MstscStubs.cs 代替）。
#   2. 接口联调：临时启动一个 Gate（数据放在临时目录，结束后删除），用客户端自己的接口代码走完整流程。
#
# 需要 Go 和 .NET SDK 8 及以上，Mac 上：brew install go dotnet
# 端口被占用时可以换：YW_API_PORT=28443 YW_PROXY_PORT=33389 YW_WIN_PORT=43389 ./check.sh
#
# 注意：这里通过不代表在 Windows 上一定能通过。远程桌面控件相关的代码只做了编译检查（对照的是替身），
# 真正的连接、自动填密码、服务器证书比对仍要按 docs/testing.md 在 Windows 上测试。
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
gate_src="$here/../../gate"
api_port="${YW_API_PORT:-18443}"
proxy_port="${YW_PROXY_PORT:-23389}"
win_port="${YW_WIN_PORT:-33389}"

for tool in go dotnet curl openssl; do
  command -v "$tool" >/dev/null || { echo "缺少 $tool（Mac 上：brew install go dotnet）" >&2; exit 1; }
done
export DOTNET_CLI_TELEMETRY_OPTOUT=1 DOTNET_NOLOGO=1

work="$(mktemp -d)"
gate_pid=""
cleanup() {
  if [ -n "$gate_pid" ]; then kill "$gate_pid" 2>/dev/null || true; wait "$gate_pid" 2>/dev/null || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

# 编译输出先写到文件，失败时才显示
build() {
  if ! dotnet build "$@" -nologo -tl:off >"$work/build.log" 2>&1; then
    grep -E 'error|warning' "$work/build.log" | sort -u >&2 || cat "$work/build.log" >&2
    echo "  失败  编译没有通过" >&2
    exit 1
  fi
}

echo "== 1/2 编译检查（.NET Framework 4.8）"
build "$here/CompileCheck/CompileCheck.csproj"
echo "  通过  客户端全部源码编译通过，没有警告"

echo "== 2/2 接口联调"
echo "  编译 Gate 和联调程序…"
(cd "$gate_src" && go build -o "$work/yunway-gate" ./cmd/yunway-gate)
build "$here/ApiHarness/ApiHarness.csproj" -o "$work/harness"

cat >"$work/config.json" <<JSON
{
  "data_dir": "$work/data",
  "master_key_file": "$work/master.key",
  "api": {"listen": "127.0.0.1:$api_port"},
  "proxy": {"listen": "127.0.0.1:$proxy_port", "public_host": "127.0.0.1", "public_port": $proxy_port},
  "security": {"pubkey_policy": "off"}
}
JSON
# 假 Windows 只回复协商结果、不做 TLS，没法让 Gate 取证书，所以这里关掉证书比对（Gate 自己的 go test 覆盖了比对）。
export YUNWAY_CONFIG="$work/config.json"
gate="$work/yunway-gate"
user_pass="$(openssl rand -hex 8)Aa1!"
win_pass="$(openssl rand -hex 8)Bb2!"

"$gate" init >/dev/null
"$gate" user add -username alice -display 测试用户 -password "$user_pass" >/dev/null
"$gate" user add -username colleague -display 同事 -password "$user_pass" >/dev/null
"$gate" server add -name win1 -group 测试 -address "127.0.0.1:$win_port" >/dev/null
"$gate" cred set -server win1 -win-user 'WIN1\yunway' -win-password "$win_pass" >/dev/null
"$gate" grant add -user alice -server win1 >/dev/null
"$gate" grant add -user colleague -group 测试 >/dev/null

"$gate" serve >"$work/gate.log" 2>&1 &
gate_pid=$!
for _ in $(seq 50); do
  curl -fsS "http://127.0.0.1:$api_port/healthz" >/dev/null 2>&1 && break
  kill -0 "$gate_pid" 2>/dev/null || break
  sleep 0.1
done
if ! curl -fsS "http://127.0.0.1:$api_port/healthz" >/dev/null 2>&1; then
  echo "Gate 没有启动成功（端口可能被占用），日志：" >&2
  cat "$work/gate.log" >&2
  exit 1
fi

# 客户端的数据目录（日志、设置）放到临时目录，不写到本机用户目录
XDG_CONFIG_HOME="$work/home" dotnet "$work/harness/ApiHarness.dll" \
  "http://127.0.0.1:$api_port" alice "$user_pass" "$win_port" "$gate" || {
  echo "Gate 日志：" >&2
  cat "$work/gate.log" >&2
  exit 1
}

# Gate 的日志、审计、会话记录、状态文件里都不应出现明文密码
if grep -D skip -rqF -e "$user_pass" -e "$win_pass" "$work/data" "$work/gate.log"; then
  echo "  失败  Gate 的数据或日志里出现了明文密码" >&2
  exit 1
else
  status=$?
  if [ "$status" -ne 1 ]; then
    echo "  失败  无法完整检查 Gate 的数据和日志" >&2
    exit "$status"
  fi
fi
echo "  通过  Gate 的数据和日志里没有明文密码"
echo "全部检查通过"
