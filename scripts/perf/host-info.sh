#!/bin/sh
# 采集 10 万+ 图库性能文档所需的主机基础信息。
#
# 在运行 iphoto 的 NAS 主机上执行；输出是一张可直接粘贴进 Markdown 的表格。
# 只采集 OS、内核、CPU、内存、Swap 和数据目录所在文件系统的类型与容量。
# 不输出主机名、用户名、IP、文件路径、挂载点、设备名或磁盘序列号。

set -u

usage() {
	cat <<'EOF'
用法: host-info.sh [iphoto 数据目录]

  在运行 iphoto 的 NAS 主机上执行。可选的数据目录只用于读取所在文件系统的
  类型与容量，脚本不会输出该目录或挂载点。

示例:
  sh scripts/perf/host-info.sh /path/to/iphoto/library
EOF
}

case "${1:-}" in
  -h|--help)
    usage
    exit 0
    ;;
esac

DATA_DIR=${1:-}

have() {
  command -v "$1" >/dev/null 2>&1
}

# 统一清理成单行，避免值里的换行/竖线破坏 Markdown 表格。
clean() {
  printf '%s' "$1" | tr '\n\r|' '   ' | sed 's/^[[:space:]]*//; s/[[:space:]]*$//'
}

row() {
  printf '| %s | %s |\n' "$1" "$(clean "$2")"
}

bytes_to_gib() {
  awk -v b="$1" 'BEGIN { printf "%.1f GiB", b / 1073741824 }'
}

kb_to_human() {
  awk -v k="$1" 'BEGIN {
    b = k * 1024
    if (b >= 1099511627776) printf "%.1f TiB", b / 1099511627776
    else if (b >= 1073741824) printf "%.1f GiB", b / 1073741824
    else printf "%.1f MiB", b / 1048576
  }'
}

timestamp=$(date '+%Y-%m-%dT%H:%M:%S%z')

os_name=""
if [ -r /etc/os-release ]; then
  os_name=$(LC_ALL=C awk -F= '
    /^PRETTY_NAME=/ {
      sub(/^PRETTY_NAME=/, "")
      gsub(/^"|"$/, "")
      print
      exit
    }' /etc/os-release)
fi
if [ -z "$os_name" ] && have sw_vers; then
  os_name="$(sw_vers -productName 2>/dev/null || true) $(sw_vers -productVersion 2>/dev/null || true)"
fi
[ -n "$os_name" ] || os_name=$(uname -s)

kernel=$(uname -r 2>/dev/null || true)
arch=$(uname -m 2>/dev/null || true)

cpu_model=""
if [ -r /proc/cpuinfo ]; then
  cpu_model=$(LC_ALL=C awk -F: '
    /^model name[ \t]*:/ { sub(/^[ \t]+/, "", $2); print $2; exit }' /proc/cpuinfo)
  if [ -z "$cpu_model" ]; then
    cpu_model=$(LC_ALL=C awk -F: '
      /^(Hardware|Processor)[ \t]*:/ { sub(/^[ \t]+/, "", $2); print $2; exit }' /proc/cpuinfo)
  fi
fi
if [ -z "$cpu_model" ] && have sysctl; then
  cpu_model=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || true)
fi
if [ -z "$cpu_model" ] && have lscpu; then
  cpu_model=$(LC_ALL=C lscpu 2>/dev/null | LC_ALL=C awk -F: '
    /^Model name[ \t]*:/ { sub(/^[ \t]+/, "", $2); print $2; exit }')
fi
[ -n "$cpu_model" ] || cpu_model="未获取"

logical_cpus=""
if have getconf; then
  logical_cpus=$(getconf _NPROCESSORS_ONLN 2>/dev/null || true)
fi
[ -n "$logical_cpus" ] || logical_cpus=$(nproc 2>/dev/null || true)
if [ -z "$logical_cpus" ] && have sysctl; then
  logical_cpus=$(sysctl -n hw.logicalcpu 2>/dev/null || true)
fi

physical_cpus=""
if have lscpu; then
  sockets=$(LC_ALL=C lscpu 2>/dev/null | LC_ALL=C awk -F: '
    /^Socket\(s\)[ \t]*:/ { gsub(/[^0-9]/, "", $2); print $2; exit }')
  cores_per_socket=$(LC_ALL=C lscpu 2>/dev/null | LC_ALL=C awk -F: '
    /^Core\(s\) per socket[ \t]*:/ { gsub(/[^0-9]/, "", $2); print $2; exit }')
  if [ -n "$sockets" ] && [ -n "$cores_per_socket" ]; then
    physical_cpus=$((sockets * cores_per_socket))
  fi
fi
if [ -z "$physical_cpus" ] && [ -r /proc/cpuinfo ]; then
  physical_cpus=$(LC_ALL=C awk -F: '
    /^physical id[ \t]*:/ { gsub(/[^0-9]/, "", $2); physical = $2 }
    /^core id[ \t]*:/ { gsub(/[^0-9]/, "", $2); seen[physical ":" $2] = 1 }
    END { if (length(seen) > 0) print length(seen) }' /proc/cpuinfo)
fi
if [ -z "$physical_cpus" ] && have sysctl; then
  physical_cpus=$(sysctl -n hw.physicalcpu 2>/dev/null || true)
fi

if [ -n "$logical_cpus" ] && [ -n "$physical_cpus" ]; then
  cpu_cores="${logical_cpus} 逻辑 / ${physical_cpus} 物理"
elif [ -n "$logical_cpus" ]; then
  cpu_cores="${logical_cpus} 逻辑"
else
  cpu_cores="未获取"
fi

memory_bytes=""
if [ -r /proc/meminfo ]; then
  memory_kb=$(LC_ALL=C awk '/^MemTotal:/ { print $2; exit }' /proc/meminfo)
  if [ -n "$memory_kb" ]; then
    memory_bytes=$((memory_kb * 1024))
  fi
fi
if [ -z "$memory_bytes" ] && have sysctl; then
  memory_bytes=$(sysctl -n hw.memsize 2>/dev/null || true)
fi
if [ -n "$memory_bytes" ]; then
  memory_text=$(bytes_to_gib "$memory_bytes")
else
  memory_text="未获取"
fi

swap_text=""
if [ -r /proc/meminfo ]; then
  swap_kb=$(LC_ALL=C awk '/^SwapTotal:/ { print $2; exit }' /proc/meminfo)
  if [ -n "$swap_kb" ]; then
    if [ "$swap_kb" = "0" ]; then
      swap_text="0 B（未启用）"
    else
      swap_text=$(kb_to_human "$swap_kb")
    fi
  fi
fi
[ -n "$swap_text" ] || swap_text="未获取"

fs_text="未提供数据目录"
if [ -n "$DATA_DIR" ]; then
  if [ ! -d "$DATA_DIR" ]; then
    echo "数据目录不存在或不可读，已跳过文件系统信息。" >&2
    fs_text="未获取（数据目录不可读）"
  else
    fs_type=""
    total_kb=""
    avail_kb=""
    line=""
    if line=$(LC_ALL=C df -PTk "$DATA_DIR" 2>/dev/null | LC_ALL=C awk 'NR == 2 { print $2, $3, $5; exit }') && [ -n "$line" ]; then
      set -- $line
      fs_type=$1
      total_kb=$2
      avail_kb=$3
    elif line=$(LC_ALL=C df -Pk "$DATA_DIR" 2>/dev/null | LC_ALL=C awk 'NR == 2 { print $2, $4; exit }') && [ -n "$line" ]; then
      set -- $line
      fs_type="未获取"
      total_kb=$1
      avail_kb=$2
    fi
    if [ -n "$total_kb" ] && [ -n "$avail_kb" ]; then
      fs_text="${fs_type}，总 $(kb_to_human "$total_kb")，可用 $(kb_to_human "$avail_kb")"
    else
      fs_text="未获取"
    fi
  fi
fi

printf '| 项 | 值 |\n'
printf '| --- | --- |\n'
row "采集时间" "$timestamp"
row "操作系统" "$os_name"
row "内核 / 架构" "${kernel} / ${arch}"
row "CPU" "$cpu_model"
row "CPU 核心" "$cpu_cores"
row "内存" "$memory_text"
row "Swap" "$swap_text"
row "数据所在文件系统" "$fs_text"
