#!/bin/sh
# 从 iphoto 的 app.log 中汇总接口耗时。
#
# 只读取 `msg=api` 的访问日志行，按归一化后的「方法 + 路由」统计请求数、
# 非 2xx 数量、p50、p95 与最大耗时。输出为可直接粘贴进文档的 Markdown 表格。
#
# 归一化会把 64 位十六进制 hash 替换为 {hash}，把纯数字路径段替换为 {id}，
# 因此输出中不会出现单张图片的 hash、文件名或路径。

set -eu

usage() {
	cat <<'EOF'
用法: api-latency.sh LOG [LOG...]

  LOG 是 iphoto 的 app.log（可传多个滚动文件，按时间顺序排列更好，但非必需）。
  分位数采用 nearest-rank 口径：p = 排序后第 ceil(n * p / 100) 个值。
  耗时来自日志字段 dur_ms，是服务端处理请求的毫秒数（含数据库/文件 I/O，
  不含浏览器渲染与网络传输）。

示例:
  sh scripts/perf/api-latency.sh runtime/logs/app.log
EOF
}

case "${1:-}" in
  -h|--help)
    usage
    exit 0
    ;;
  "")
    usage >&2
    exit 2
    ;;
esac

for log_file in "$@"; do
  if [ ! -r "$log_file" ]; then
    echo "无法读取日志文件: $log_file" >&2
    exit 1
  fi
done

LC_ALL=C awk '
function normalize(path,   parts, n, i, part, out, start, leading) {
  n = split(path, parts, "/")
  out = ""
  leading = substr(path, 1, 1) == "/" ? 1 : 0
  start = leading ? 2 : 1
  for (i = start; i <= n; i++) {
    part = parts[i]
    if (length(part) == 64 && part ~ /^[0-9a-fA-F]+$/) {
      part = "{hash}"
    } else if (part ~ /^[0-9]+$/) {
      part = "{id}"
    }
    out = out (i > start ? "/" : "") part
  }
  if (leading) out = "/" out
  return out
}

function qsort(values, lo, hi,   i, j, pivot, tmp) {
  if (lo >= hi) return
  pivot = values[int((lo + hi) / 2)] + 0
  i = lo
  j = hi
  while (i <= j) {
    while (values[i] + 0 < pivot) i++
    while (values[j] + 0 > pivot) j--
    if (i <= j) {
      tmp = values[i]; values[i] = values[j]; values[j] = tmp
      i++
      j--
    }
  }
  if (lo < j) qsort(values, lo, j)
  if (i < hi) qsort(values, i, hi)
}

function quantile(values, n, percent,   rank) {
  if (n <= 0) return 0
  rank = int((n * percent + 99) / 100)
  if (rank < 1) rank = 1
  if (rank > n) rank = n
  return values[rank] + 0
}

BEGIN {
  total = 0
  ignored = 0
  nkeys = 0
  ncodes = 0
}

{
  sub(/\r$/, "", $0)

  # 逐行解析 key=value；值里若有空格会被 Go slog 加引号，这里只针对本项目的
  # 固定访问日志字段（method/path/status/dur_ms）使用，够用且不依赖 gawk。
  split("", fields)
  for (i = 1; i <= NF; i++) {
    eq = index($i, "=")
    if (eq <= 1) continue
    key = substr($i, 1, eq - 1)
    value = substr($i, eq + 1)
    if (length(value) >= 2 && substr(value, 1, 1) == "\"" && substr(value, length(value), 1) == "\"") {
      value = substr(value, 2, length(value) - 2)
    }
    fields[key] = value
  }

  if (fields["msg"] != "api" || fields["path"] == "" || fields["dur_ms"] !~ /^[0-9]+$/) {
    ignored++
    next
  }

  total++
  normalized = normalize(fields["path"])
  method = fields["method"] == "" ? "?" : fields["method"]
  route = method " " normalized
  dur = fields["dur_ms"] + 0
  status = fields["status"] + 0

  if (!(route in counts)) {
    keys[++nkeys] = route
    methods[route] = method
    paths[route] = normalized
    series[route] = dur
  } else {
    series[route] = series[route] "," dur
  }
  counts[route]++
  if (status < 200 || status >= 300) bad[route]++

  code_text = fields["status"] == "" ? "unknown" : fields["status"]
  if (!(code_text in code_seen)) {
    code_seen[code_text] = 1
    codes[++ncodes] = code_text
  }
  code_counts[code_text]++

  if (fields["time"] != "") {
    if (first_time == "" || fields["time"] < first_time) first_time = fields["time"]
    if (last_time == "" || fields["time"] > last_time) last_time = fields["time"]
  }

  if (total == 1) overall_series = dur
  else overall_series = overall_series "," dur
}

END {
  if (total == 0) {
    printf "未找到 msg=api 且带 dur_ms 的日志行（已忽略 %d 行）。\n", ignored
    exit 0
  }

  # 路由按字典序排列，保证多次运行输出顺序稳定。
  for (i = 2; i <= nkeys; i++) {
    current = keys[i]
    j = i - 1
    while (j >= 1 && keys[j] > current) {
      keys[j + 1] = keys[j]
      j--
    }
    keys[j + 1] = current
  }

  # 状态码按数值排序。
  for (i = 2; i <= ncodes; i++) {
    current = codes[i]
    j = i - 1
    while (j >= 1 && codes[j] + 0 > current + 0) {
      codes[j + 1] = codes[j]
      j--
    }
    codes[j + 1] = current
  }

  overall_n = split(overall_series, overall_values, ",")
  qsort(overall_values, 1, overall_n)

  printf "API 请求数: %d（忽略非 API 行: %d）\n", total, ignored
  if (first_time != "") {
    printf "时间范围: %s ~ %s\n", first_time, last_time
  }
  printf "状态码:"
  for (i = 1; i <= ncodes; i++) {
    printf " %s=%d", codes[i], code_counts[codes[i]]
  }
  printf "\n"
  printf "整体耗时（ms）: p50=%d p95=%d max=%d\n", quantile(overall_values, overall_n, 50), quantile(overall_values, overall_n, 95), overall_values[overall_n] + 0
  printf "\n"
  printf "| 方法 | 归一化路由 | 请求数 | 非 2xx | p50 (ms) | p95 (ms) | 最大 (ms) |\n"
  printf "| --- | --- | ---: | ---: | ---: | ---: | ---: |\n"

  for (i = 1; i <= nkeys; i++) {
    route = keys[i]
    n = split(series[route], values, ",")
    qsort(values, 1, n)
    printf "| %s | %s | %d | %d | %d | %d | %d |\n", \
      methods[route], paths[route], counts[route], bad[route] + 0, \
      quantile(values, n, 50), quantile(values, n, 95), values[n] + 0
  }
}
' "$@"
