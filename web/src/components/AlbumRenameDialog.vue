<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'

import { albumsApi } from '@/api/albums'
import { errorMessage } from '@/api/settings'
import type { Album } from '@/api/types'
import { ALBUM_NAME_MAX_LENGTH, albumNameError, normalizeAlbumName } from '@/utils/albumName'

const props = defineProps<{ album: Album }>()
const emit = defineEmits<{ close: []; renamed: [album: Album] }>()

const name = ref(props.album.name)
const error = ref('')
const saving = ref(false)
const input = ref<HTMLInputElement | null>(null)

watch(
  () => props.album,
  async (album) => {
    name.value = album.name
    error.value = ''
    saving.value = false
    await nextTick()
    input.value?.focus()
    input.value?.select()
  },
  { immediate: true },
)

function close(): void {
  if (saving.value) return
  emit('close')
}

async function submit(): Promise<void> {
  if (saving.value) return
  const message = albumNameError(name.value)
  if (message) {
    error.value = message
    return
  }
  const nextName = normalizeAlbumName(name.value)
  if (nextName === props.album.name) {
    emit('close')
    return
  }
  saving.value = true
  error.value = ''
  try {
    const updated = await albumsApi.update(props.album.id, { name: nextName })
    emit('renamed', updated)
  } catch (err) {
    // 失败时保留原名称与当前输入，方便修改后重试。
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <Teleport to="body">
    <div class="modal-backdrop" @click.self="close" @keydown.esc="close">
      <form
        class="modal rename-dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby="album-rename-title"
        @submit.prevent="submit"
      >
        <h2 id="album-rename-title">重命名相册</h2>
        <label class="field-label" for="album-rename-input">相册名</label>
        <input
          id="album-rename-input"
          ref="input"
          v-model="name"
          class="input rename-input"
          type="text"
          autocomplete="off"
          spellcheck="false"
          :disabled="saving"
          @input="error = ''"
        />
        <p class="hint dim">最多 {{ ALBUM_NAME_MAX_LENGTH }} 个字符，保存时会去掉首尾空白。</p>
        <p v-if="error" class="banner error rename-error" role="alert">{{ error }}</p>
        <div class="toolbar rename-actions">
          <button type="button" class="btn" :disabled="saving" @click="close">取消</button>
          <button type="submit" class="btn btn-primary" :disabled="saving">
            {{ saving ? '保存中…' : '保存' }}
          </button>
        </div>
      </form>
    </div>
  </Teleport>
</template>

<style scoped>
.rename-dialog {
  width: min(420px, 100%);
}

.rename-dialog h2 {
  margin: 0 0 12px;
  font-size: 16px;
  font-weight: 600;
}

.rename-input {
  width: 100%;
}

.rename-error {
  margin: 10px 0 0;
}

.rename-actions {
  justify-content: flex-end;
  margin-top: 14px;
}
</style>
