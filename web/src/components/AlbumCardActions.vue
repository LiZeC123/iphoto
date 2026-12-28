<script setup lang="ts">
import type { Album } from '@/api/types'

withDefaults(
  defineProps<{
    album: Album
    favoriteBusy: boolean
    deleteBusy: boolean
    menuOpen: boolean
    showDetail?: boolean
  }>(),
  { showDetail: false },
)

defineEmits<{
  favorite: []
  'toggle-menu': []
  rename: []
  'view-detail': []
  delete: []
}>()
</script>

<template>
  <div class="album-card-actions">
    <button
      type="button"
      class="album-card-heart"
      :class="{ on: album.favorite }"
      :disabled="favoriteBusy || deleteBusy"
      :aria-label="album.favorite ? `取消收藏 ${album.name}` : `收藏 ${album.name}`"
      :aria-pressed="album.favorite"
      @click.stop="$emit('favorite')"
    >
      <span aria-hidden="true">{{ album.favorite ? '♥' : '♡' }}</span>
    </button>

    <button
      type="button"
      class="album-card-menu-button"
      :disabled="deleteBusy"
      :aria-expanded="menuOpen"
      :aria-label="`${album.name} 的操作`"
      @click.stop="$emit('toggle-menu')"
    >
      ⋯
    </button>
    <div v-if="menuOpen" class="album-card-menu" role="menu" @click.stop>
      <button
        v-if="showDetail"
        type="button"
        role="menuitem"
        :disabled="deleteBusy"
        @click.stop="$emit('view-detail')"
      >
        查看详情
      </button>
      <button
        type="button"
        role="menuitem"
        :disabled="deleteBusy"
        @click.stop="$emit('rename')"
      >
        重命名相册
      </button>
      <button
        type="button"
        role="menuitem"
        class="danger"
        :disabled="deleteBusy"
        @click.stop="$emit('delete')"
      >
        删除相册
      </button>
    </div>
  </div>
</template>

<style scoped>
.album-card-actions {
  display: contents;
}

.album-card-heart,
.album-card-menu-button {
  position: absolute;
  z-index: 2;
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: rgba(15, 17, 21, 0.72);
  color: rgba(255, 255, 255, 0.72);
  font-size: 23px;
  line-height: 1;
  cursor: pointer;
  backdrop-filter: blur(5px);
}

.album-card-heart {
  top: 8px;
  left: 8px;
}

.album-card-heart.on {
  color: #ff3d5f;
  text-shadow: 0 1px 5px rgba(0, 0, 0, 0.45);
}

.album-card-menu-button {
  top: 8px;
  right: 8px;
  font-size: 21px;
}

.album-card-heart:disabled,
.album-card-menu-button:disabled {
  cursor: progress;
  opacity: 0.55;
}

.album-card-menu {
  position: absolute;
  z-index: 4;
  top: 50px;
  right: 8px;
  min-width: 112px;
  padding: 5px;
  border: 1px solid var(--border);
  border-radius: 9px;
  background: var(--bg-elevated);
  box-shadow: 0 14px 32px rgba(0, 0, 0, 0.45);
}

.album-card-menu button {
  width: 100%;
  min-height: 38px;
  padding: 0 11px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--text);
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.album-card-menu button:hover {
  background: rgba(255, 255, 255, 0.06);
}

.album-card-menu .danger {
  color: var(--bad);
}

.album-card-menu .danger:hover {
  background: rgba(224, 90, 90, 0.1);
}

@media (max-width: 767px) {
  .album-card-heart,
  .album-card-menu-button {
    width: 40px;
    height: 40px;
  }
}
</style>
