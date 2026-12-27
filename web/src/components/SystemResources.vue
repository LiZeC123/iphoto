<script setup lang="ts">
import { onMounted, ref } from 'vue'

import { errorMessage } from '@/api/settings'
import { transcodeApi, type SystemInfo } from '@/api/transcode'
import { formatBytes } from '@/utils/format'

withDefaults(defineProps<{ compact?: boolean }>(), { compact: false })

const info = ref<SystemInfo | null>(null)
const error = ref('')

onMounted(async () => {
  try {
    info.value = await transcodeApi.systemInfo()
  } catch (err) {
    error.value = errorMessage(err)
  }
})
</script>

<template>
  <div class="system-resources" :class="{ compact }">
    <p v-if="error" class="hint error-text">{{ error }}</p>
    <template v-else-if="info">
      <dl class="kv">
        <dt>CPU</dt>
        <dd>{{ info.cpu.model }} · {{ info.cpu.logical_cores }} 个逻辑核心 · {{ info.cpu.architecture }}</dd>
        <template v-for="(disk, index) in info.disks" :key="disk.path">
          <dt>磁盘{{ info.disks.length > 1 ? index + 1 : '' }}</dt>
          <dd>
            可用 {{ formatBytes(disk.free_bytes) }} / 共 {{ formatBytes(disk.total_bytes) }}
            <span class="dim path">（{{ disk.path }}）</span>
          </dd>
        </template>
      </dl>
    </template>
    <p v-else class="dim">正在读取 CPU 与磁盘信息…</p>
  </div>
</template>

<style scoped>
.system-resources { margin-top: 12px; }
.system-resources.compact { margin: 10px 0 0; padding: 10px 12px; border: 1px solid var(--border, #ddd); border-radius: 8px; }
.kv { display: grid; grid-template-columns: 68px 1fr; gap: 5px 10px; margin: 0; font-size: 13px; }
.kv dt { color: var(--text-dim); }
.kv dd { margin: 0; }
.path { word-break: break-all; }
.error-text { color: #c0392b; }
</style>
