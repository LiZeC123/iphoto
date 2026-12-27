<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { albumsApi } from '@/api/albums'
import { assetsApi } from '@/api/assets'
import { hiddenApi, type AssetOpResult } from '@/api/hidden'
import { errorMessage } from '@/api/settings'
import { tagsApi } from '@/api/tags'
import type { Album, Tag } from '@/api/types'
import TagSelector from '@/components/TagSelector.vue'
import TranscodeDialog from '@/components/TranscodeDialog.vue'

const props = withDefaults(
  defineProps<{
    selected: Set<string>
    /** library：图库/时间线的完整批量操作；hidden：隐藏页的解除隐藏。 */
    mode?: 'library' | 'hidden'
    hiddenMode?: boolean
  }>(),
  { mode: 'library', hiddenMode: false },
)

const emit = defineEmits<{
  reload: []
  exit: []
  clear: []
  'tag-removed': [name: string]
  notice: [message: string]
  error: [message: string]
}>()

const busy = ref(false)
const albums = ref<Album[]>([])
const targetAlbum = ref('')
const batchTags = ref<string[]>([])
const selectedTags = ref<Tag[]>([])
const transcodeOpen = ref(false)

let summaryTimer: ReturnType<typeof setTimeout> | undefined

const selectedCount = computed(() => props.selected.size)
const isLibrary = computed(() => props.mode === 'library')

async function refreshSelectedTags(): Promise<void> {
  if (!isLibrary.value || !selectedCount.value) {
    selectedTags.value = []
    return
  }
  try {
    selectedTags.value = (await tagsApi.summary([...props.selected])).items
  } catch (err) {
    emit('error', errorMessage(err))
  }
}

function scheduleTagsSummary(): void {
  if (summaryTimer) clearTimeout(summaryTimer)
  summaryTimer = setTimeout(() => void refreshSelectedTags(), 120)
}

watch(() => props.selected, scheduleTagsSummary)
onBeforeUnmount(() => {
  if (summaryTimer) clearTimeout(summaryTimer)
})

async function loadAlbums(): Promise<void> {
  if (!isLibrary.value) return
  try {
    albums.value = (await albumsApi.list('', 'manual')).items
  } catch (err) {
    emit('error', errorMessage(err))
  }
}

onMounted(() => {
  void loadAlbums()
  void refreshSelectedTags()
})

function failureSuffix(results: AssetOpResult[]): string {
  const failures = results.filter((item) => !item.ok)
  if (!failures.length) return ''
  return `，${failures.length} 张失败：${failures[0].error ?? '未知错误'}`
}

function onTranscodeCompleted(): void {
  transcodeOpen.value = false
  emit('notice', '转码批次已结束；图库已刷新。')
  emit('reload')
  emit('exit')
}

async function batchAddTags(): Promise<void> {
  if (!selectedCount.value || !batchTags.value.length) return
  const names = [...batchTags.value]
  busy.value = true
  try {
    await tagsApi.batch([...props.selected], names)
    emit('notice', `已为 ${selectedCount.value} 个文件添加标签：${names.join('、')}`)
    batchTags.value = []
    await refreshSelectedTags()
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function removeTagFromSelection(tag: Tag): Promise<void> {
  if (!selectedCount.value) return
  busy.value = true
  try {
    await tagsApi.batch([...props.selected], [], [tag.name])
    emit('notice', `已从 ${selectedCount.value} 个文件移除标签：${tag.name}`)
    selectedTags.value = selectedTags.value.filter((item) => item.id !== tag.id)
    emit('tag-removed', tag.name)
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function batchAddToAlbum(): Promise<void> {
  if (!selectedCount.value || !targetAlbum.value) return
  busy.value = true
  try {
    const res = await albumsApi.addItems(Number(targetAlbum.value), [...props.selected])
    emit('notice', `已加入相册 ${res.added} 张`)
    emit('reload')
    emit('exit')
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function batchExport(): Promise<void> {
  if (!selectedCount.value) return
  const now = new Date()
  const stamp = `${now.getFullYear()}${String(now.getMonth() + 1).padStart(2, '0')}${String(now.getDate()).padStart(2, '0')}-${String(now.getHours()).padStart(2, '0')}${String(now.getMinutes()).padStart(2, '0')}`
  const name = window.prompt('导出子目录名称（创建在 runtime/exports/ 下）', `导出-${stamp}`)
  if (name === null || !name.trim()) return
  busy.value = true
  try {
    const res = await assetsApi.batchExport([...props.selected], name.trim())
    emit(
      'notice',
      `已导出 ${res.exported} 张到 ${res.target_dir}${
        res.failures.length ? `（${res.failures.length} 张失败）` : ''
      }`,
    )
    emit('exit')
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function batchDelete(): Promise<void> {
  if (!selectedCount.value) return
  busy.value = true
  try {
    const res = await assetsApi.batchDelete([...props.selected])
    const succeeded = res.results.filter((item) => item.ok).length
    emit(
      'notice',
      `已移入回收站 ${succeeded} 张${failureSuffix(
        res.results.map((item) => ({ hash: item.hash, ok: item.ok, error: item.error })),
      )}`,
    )
    emit('reload')
    emit('exit')
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function batchHide(): Promise<void> {
  if (!selectedCount.value) return
  busy.value = true
  try {
    const res = await hiddenApi.hide([...props.selected])
    emit('notice', `已隐藏 ${res.hidden} 张${failureSuffix(res.results)}`)
    emit('reload')
    emit('exit')
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function batchUnhide(): Promise<void> {
  if (!selectedCount.value) return
  busy.value = true
  try {
    const res = await hiddenApi.unhide([...props.selected])
    emit('notice', `已解除隐藏 ${res.unhidden} 张${failureSuffix(res.results)}`)
    emit('reload')
    emit('exit')
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="batch-bar">
    <div v-if="isLibrary" class="batch-row">
      <span class="batch-count">已选 {{ selectedCount }} 张</span>
      <div class="selected-tags">
        <span v-if="!selectedTags.length" class="dim">选中图片暂无标签</span>
        <button
          v-for="tag in selectedTags"
          :key="tag.id"
          type="button"
          class="selected-tag"
          :disabled="busy || !selectedCount"
          :title="`从选中的图片中移除标签「${tag.name}」`"
          @click="removeTagFromSelection(tag)"
        >
          {{ tag.name }}
          <span class="selected-tag-count">{{ tag.count }}</span>
          <span class="selected-tag-x">×</span>
        </button>
      </div>
    </div>

    <div v-else class="batch-row">
      <span class="batch-count">已选 {{ selectedCount }} 张</span>
      <span class="dim">隐藏图片不可删除；解除隐藏后会回到图库。</span>
    </div>

    <div v-if="isLibrary" class="batch-row">
      <TagSelector
        v-model="batchTags"
        placement="top"
        placeholder="选择或输入要添加的标签"
        class="batch-tags"
      />
      <button
        class="btn btn-sm btn-primary"
        :disabled="busy || !selectedCount || !batchTags.length"
        @click="batchAddTags"
      >
        添加标签
      </button>
      <select v-model="targetAlbum" class="select" :disabled="!albums.length">
        <option value="">{{ albums.length ? '选择相册…' : '暂无普通相册' }}</option>
        <option v-for="album in albums" :key="album.id" :value="String(album.id)">
          {{ album.name }}
        </option>
      </select>
      <button
        class="btn btn-sm"
        :disabled="busy || !selectedCount || !targetAlbum"
        @click="batchAddToAlbum"
      >
        加入相册
      </button>
      <button class="btn btn-sm" :disabled="busy || !selectedCount" @click="batchExport">
        导出
      </button>
      <button
        class="btn btn-sm"
        :disabled="busy || !selectedCount"
        @click="transcodeOpen = true"
      >
        转码视频
      </button>
      <button
        v-if="hiddenMode"
        class="btn btn-sm"
        :disabled="busy || !selectedCount"
        @click="batchHide"
      >
        隐藏图片
      </button>
      <button class="btn btn-sm btn-danger" :disabled="busy || !selectedCount" @click="batchDelete">
        移入回收站
      </button>
      <button class="btn btn-sm" :disabled="!selectedCount" @click="emit('clear')">清空选择</button>
    </div>

    <div v-else class="batch-row">
      <button class="btn btn-sm btn-primary" :disabled="busy || !selectedCount" @click="batchUnhide">
        解除隐藏（{{ selectedCount }}）
      </button>
      <button class="btn btn-sm" :disabled="!selectedCount" @click="emit('clear')">清空选择</button>
    </div>

    <TranscodeDialog
      v-if="isLibrary"
      :open="transcodeOpen"
      :hashes="[...selected]"
      @close="transcodeOpen = false"
      @completed="onTranscodeCompleted"
    />
  </div>
</template>
