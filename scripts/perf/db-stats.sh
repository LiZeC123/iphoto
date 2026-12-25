#!/bin/sh
# 只读聚合 library.sqlite 的规模指标，供 10 万+ 图库性能文档使用。
#
# 输出为 Markdown 表格。只读取聚合数量与数值，不读取 original_name、rel_path、
# source_path、note 等可能包含图片名/路径的字段。

set -eu

usage() {
	cat <<'EOF'
用法: db-stats.sh LIBRARY_SQLITE

  对 iphoto 的 library.sqlite 做只读聚合统计并输出 Markdown。
  需要 sqlite3 命令行工具；不会修改数据库。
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

if ! command -v sqlite3 >/dev/null 2>&1; then
  echo "需要 sqlite3 命令行工具。" >&2
  exit 1
fi

DB=$1
if [ ! -f "$DB" ] || [ ! -r "$DB" ]; then
  echo "数据库文件不存在或不可读。" >&2
  exit 1
fi

q() {
  sqlite3 -batch -noheader -separator '|' "$DB" "$1"
}

row() {
  printf '| %s | %s |\n' "$1" "$2"
}

db_bytes=$(wc -c < "$DB" | tr -d ' ')
db_mib=$(awk -v b="$db_bytes" 'BEGIN { printf "%.1f", b / 1048576 }')
page_size=$(q 'PRAGMA page_size;')
page_count=$(q 'PRAGMA page_count;')
freelist=$(q 'PRAGMA freelist_count;')
journal_mode=$(q 'PRAGMA journal_mode;')
integrity=$(q 'PRAGMA integrity_check;')

total_assets=$(q 'SELECT COUNT(*) FROM assets;')
ready_assets=$(q "SELECT COUNT(*) FROM assets WHERE status = 'ready';")
trashed_assets=$(q "SELECT COUNT(*) FROM assets WHERE status = 'trashed';")
ready_bytes=$(q "SELECT COALESCE(SUM(size), 0) FROM assets WHERE status = 'ready';")
avg_size=$(q "SELECT COALESCE(CAST(ROUND(AVG(size)) AS INTEGER), 0) FROM assets WHERE status = 'ready';")
min_size=$(q "SELECT COALESCE(MIN(size), 0) FROM assets WHERE status = 'ready';")
max_size=$(q "SELECT COALESCE(MAX(size), 0) FROM assets WHERE status = 'ready';")
ready_gib=$(awk -v b="$ready_bytes" 'BEGIN { printf "%.2f", b / 1073741824 }')
bytes_per_asset=$(awk -v b="$db_bytes" -v n="$total_assets" 'BEGIN { if (n > 0) printf "%.0f", b / n; else print 0 }')

percentile_row=$(q "
WITH ready AS (
  SELECT size, ROW_NUMBER() OVER (ORDER BY size) AS rn, COUNT(*) OVER () AS n
  FROM assets WHERE status = 'ready'
)
SELECT
  MAX(CASE WHEN rn = (n * 50 + 99) / 100 THEN size ELSE 0 END),
  MAX(CASE WHEN rn = (n * 90 + 99) / 100 THEN size ELSE 0 END),
  MAX(CASE WHEN rn = (n * 99 + 99) / 100 THEN size ELSE 0 END)
FROM ready;")
IFS='|' read -r size_p50 size_p90 size_p99 <<EOF
$percentile_row
EOF

null_dims=$(q "SELECT COUNT(*) FROM assets WHERE status = 'ready' AND (width IS NULL OR height IS NULL);")
count_width_3840=$(q "SELECT COUNT(*) FROM assets WHERE status = 'ready' AND width >= 3840;")
count_12mp=$(q "SELECT COUNT(*) FROM assets WHERE status = 'ready' AND width IS NOT NULL AND height IS NOT NULL AND width * height >= 12000000;")
max_width=$(q "SELECT COALESCE(MAX(width), 0) FROM assets WHERE status = 'ready';")
max_height=$(q "SELECT COALESCE(MAX(height), 0) FROM assets WHERE status = 'ready';")
null_taken_at=$(q "SELECT COUNT(*) FROM assets WHERE status = 'ready' AND taken_at IS NULL;")
taken_min=$(q "SELECT COALESCE(MIN(taken_at), '') FROM assets WHERE status = 'ready';")
taken_max=$(q "SELECT COALESCE(MAX(taken_at), '') FROM assets WHERE status = 'ready';")

album_total=$(q 'SELECT COUNT(*) FROM albums;')
album_manual=$(q "SELECT COUNT(*) FROM albums WHERE type = 'manual';")
album_smart=$(q "SELECT COUNT(*) FROM albums WHERE type = 'smart';")
album_favorite=$(q 'SELECT COUNT(*) FROM albums WHERE favorite = 1;')
album_visited=$(q 'SELECT COUNT(*) FROM albums WHERE visit_count > 0;')
album_items=$(q 'SELECT COUNT(*) FROM album_items;')
album_assets=$(q 'SELECT COUNT(DISTINCT hash) FROM album_items;')
album_empty=$(q 'SELECT COUNT(*) FROM albums a WHERE NOT EXISTS (SELECT 1 FROM album_items i WHERE i.album_id = a.id);')
album_size_row=$(q 'SELECT COALESCE(MIN(c), 0), COALESCE(MAX(c), 0), COALESCE(ROUND(AVG(c), 1), 0) FROM (SELECT album_id, COUNT(*) AS c FROM album_items GROUP BY album_id);')
IFS='|' read -r album_min album_max album_avg <<EOF
$album_size_row
EOF

tag_count=$(q 'SELECT COUNT(*) FROM tags;')
asset_tag_count=$(q 'SELECT COUNT(*) FROM asset_tags;')
signature_count=$(q 'SELECT COUNT(*) FROM asset_signatures;')
phone_device_count=$(q 'SELECT COUNT(*) FROM phone_devices;')
phone_media_count=$(q 'SELECT COUNT(*) FROM phone_media;')
batch_count=$(q 'SELECT COUNT(*) FROM import_batches;')

printf '### 数据库文件\n\n'
printf '| 指标 | 数值 |\n'
printf '| --- | --- |\n'
row '数据库文件大小' "${db_bytes} 字节（${db_mib} MiB）"
row 'page_size / page_count' "${page_size} 字节 / ${page_count}"
row 'freelist_count' "$freelist"
row 'journal_mode' "$journal_mode"
row 'integrity_check' "$integrity"
row '平均每条资产记录占用' "${bytes_per_asset} 字节"
printf '\n### 资产规模（ready）\n\n'
printf '| 指标 | 数值 |\n'
printf '| --- | --- |\n'
row '资产总数' "$total_assets"
row 'ready' "$ready_assets"
row 'trashed' "$trashed_assets"
row 'ready 原文件总大小' "${ready_bytes} 字节（${ready_gib} GiB）"
row '单文件大小 平均 / 最小 / 最大' "${avg_size} / ${min_size} / ${max_size} 字节"
row '单文件大小 p50 / p90 / p99' "${size_p50} / ${size_p90} / ${size_p99} 字节"
row '宽高缺失' "$null_dims"
row '宽 >= 3840' "$count_width_3840"
row '像素 >= 1200 万' "$count_12mp"
row '最大宽 / 最大高' "${max_width} / ${max_height}"
row '拍摄时间缺失' "$null_taken_at"
row '拍摄时间范围' "${taken_min} ~ ${taken_max}"
printf '\n### 格式分布（ready）\n\n'
printf '| mime | 数量 | 占比 |\n'
printf '| --- | ---: | ---: |\n'
q "SELECT mime, COUNT(*), printf('%.2f%%', 100.0 * COUNT(*) / $ready_assets)
   FROM assets WHERE status = 'ready'
   GROUP BY mime ORDER BY COUNT(*) DESC, mime;" | while IFS='|' read -r mime n pct; do
  printf '| %s | %s | %s |\n' "$mime" "$n" "$pct"
done
printf '\n### 相册、标签与其他\n\n'
printf '| 指标 | 数值 |\n'
printf '| --- | --- |\n'
row '相册总数' "$album_total"
row '普通相册 / 智能相册' "${album_manual} / ${album_smart}"
row '收藏相册 / 有访问记录' "${album_favorite} / ${album_visited}"
row '相册成员关系' "$album_items"
row '被相册引用的可用资产' "$album_assets"
row '空相册' "$album_empty"
row '每相册成员数 最少 / 最多 / 平均' "${album_min} / ${album_max} / ${album_avg}"
row '标签 / 资产-标签关系' "${tag_count} / ${asset_tag_count}"
row '相似指纹 / 手机设备 / 手机账本' "${signature_count} / ${phone_device_count} / ${phone_media_count}"
row '导入批次' "$batch_count"
