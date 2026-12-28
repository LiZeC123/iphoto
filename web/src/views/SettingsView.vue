<script setup lang="ts">
import { onMounted, ref } from 'vue'

import { fetchHealth, type Health } from '@/api/health'
import { errorMessage, settingsApi } from '@/api/settings'
import { timeRulesApi } from '@/api/timeRules'
import type { TimeRule } from '@/api/types'
import PageShell from '@/components/PageShell.vue'
import SystemResources from '@/components/SystemResources.vue'
import {
  DEFAULT_SLIDESHOW_DELAYS,
  SLIDESHOW_FAST_KEY,
  SLIDESHOW_SLOW_KEY,
  readSlideshowDelays,
  secondsInputToMs,
  slideshowMsToSecondsInput,
} from '@/utils/slideshowSettings'

const health = ref<Health | null>(null)
const rules = ref<TimeRule[]>([])
const error = ref('')
const notice = ref('')

const ruleForm = ref({ name: '', pattern: '', priority: 100 })
const testPattern = ref(`IMG_(?P<year>\\d{4})(?P<month>\\d{2})(?P<day>\\d{2})_(?P<hour>\\d{2})(?P<minute>\\d{2})(?P<second>\\d{2})`)
const testFilename = ref('IMG_20230501_120000.jpg')
const testResult = ref<{ matched: boolean; takenAt: string } | null>(null)
const testError = ref('')

const slideshowFast = ref(slideshowMsToSecondsInput(DEFAULT_SLIDESHOW_DELAYS.fastMs))
const slideshowSlow = ref(slideshowMsToSecondsInput(DEFAULT_SLIDESHOW_DELAYS.slowMs))
const slideshowError = ref('')
const slideshowNotice = ref('')
const slideshowSaving = ref(false)

const busy = ref(false)
const shuttingDown = ref(false)
const shutdownRequested = ref(false)

async function loadHealth(): Promise<void> {
  try {
    health.value = await fetchHealth()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function loadRules(): Promise<void> {
  try {
    rules.value = (await timeRulesApi.list()).items
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function loadSlideshowSettings(): Promise<void> {
  try {
    const settings = await settingsApi.all()
    const delays = readSlideshowDelays(settings)
    slideshowFast.value = slideshowMsToSecondsInput(delays.fastMs)
    slideshowSlow.value = slideshowMsToSecondsInput(delays.slowMs)
  } catch (err) {
    slideshowError.value = errorMessage(err)
  }
}

function slideshowValidationError(fastMs: number, slowMs: number): string {
  if (fastMs >= slowMs) return '快速档必须小于慢速档'
  return ''
}

async function saveSlideshowSettings(): Promise<void> {
  slideshowError.value = ''
  slideshowNotice.value = ''
  const fastMs = secondsInputToMs(slideshowFast.value)
  const slowMs = secondsInputToMs(slideshowSlow.value)
  if (fastMs === null || slowMs === null) {
    slideshowError.value = '快速档和慢速档都必须为 0.1–60.0 秒，且最多保留一位小数'
    return
  }
  const validationError = slideshowValidationError(fastMs, slowMs)
  if (validationError) {
    slideshowError.value = validationError
    return
  }
  slideshowSaving.value = true
  try {
    await settingsApi.update({
      [SLIDESHOW_FAST_KEY]: String(fastMs),
      [SLIDESHOW_SLOW_KEY]: String(slowMs),
    })
    slideshowNotice.value = '幻灯片速度已保存'
  } catch (err) {
    slideshowError.value = errorMessage(err)
  } finally {
    slideshowSaving.value = false
  }
}

function resetSlideshowSettings(): void {
  slideshowFast.value = slideshowMsToSecondsInput(DEFAULT_SLIDESHOW_DELAYS.fastMs)
  slideshowSlow.value = slideshowMsToSecondsInput(DEFAULT_SLIDESHOW_DELAYS.slowMs)
  slideshowError.value = ''
  slideshowNotice.value = '已填入默认值，点击“保存”后生效'
}

async function addRule(): Promise<void> {
  error.value = ''
  notice.value = ''
  if (!ruleForm.value.name.trim() || !ruleForm.value.pattern.trim()) {
    error.value = '规则名与正则都不能为空'
    return
  }
  busy.value = true
  try {
    await timeRulesApi.create({
      name: ruleForm.value.name.trim(),
      pattern: ruleForm.value.pattern.trim(),
      priority: Number(ruleForm.value.priority) || 100,
      enabled: true,
    })
    notice.value = '规则已创建'
    ruleForm.value = { name: '', pattern: '', priority: 100 }
    await loadRules()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    busy.value = false
  }
}

async function toggleRule(rule: TimeRule): Promise<void> {
  try {
    await timeRulesApi.update(rule.id, { enabled: !rule.enabled })
    await loadRules()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function deleteRule(rule: TimeRule): Promise<void> {
  if (!window.confirm(`删除规则「${rule.name}」？`)) return
  try {
    await timeRulesApi.remove(rule.id)
    await loadRules()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function runTest(): Promise<void> {
  testError.value = ''
  testResult.value = null
  if (!testPattern.value.trim() || !testFilename.value.trim()) {
    testError.value = '正则与文件名都不能为空'
    return
  }
  try {
    const res = await timeRulesApi.test(testPattern.value.trim(), testFilename.value.trim())
    testResult.value = { matched: res.matched, takenAt: res.taken_at }
  } catch (err) {
    testError.value = errorMessage(err)
  }
}

async function shutdownService(): Promise<void> {
  shuttingDown.value = true
  error.value = ''
  notice.value = ''
  try {
    await settingsApi.shutdown()
    shutdownRequested.value = true
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    shuttingDown.value = false
  }
}

onMounted(async () => {
  await Promise.all([loadHealth(), loadRules(), loadSlideshowSettings()])
})
</script>

<template>
  <PageShell title="设置" subtitle="运行信息、浏览与时间解析规则">
    <p v-if="error" class="banner error">{{ error }}</p>
    <p v-if="notice" class="banner">{{ notice }}</p>

    <section class="panel">
      <div class="panel-head run-info-head">
        <h2>运行信息</h2>
        <button
          class="btn btn-danger shutdown-button"
          type="button"
          :disabled="shuttingDown"
          @click="shutdownService"
        >
          {{ shuttingDown ? '正在关闭…' : '关闭 iphoto 服务' }}
        </button>
      </div>
      <dl v-if="health" class="kv">
        <dt>版本</dt><dd>{{ health.version }}（schema v{{ health.schema_version }}）</dd>
        <dt>监听</dt><dd>127.0.0.1:{{ health.port }}</dd>
        <dt>library</dt><dd class="mono">{{ health.library }}</dd>
        <dt>runtime</dt><dd class="mono">{{ health.runtime }}</dd>
        <dt>ffmpeg</dt>
        <dd>
          {{ health.ffmpeg ? '可用（视频缩略图）' : '未安装（视频缩略图不可用，MP4 仍可播放）' }}
        </dd>
      </dl>
      <SystemResources />
      <p class="hint dim">
        备份：停止服务后整体复制 library/ 即可；runtime/（缩略图、预览图、回收站、日志、导出）不需要备份。端口与路径写死，不可在运行时修改。
      </p>
    </section>

    <section class="panel">
      <div class="panel-head"><h2>浏览幻灯片</h2></div>
      <p class="hint slideshow-hint">
        设置浏览页幻灯片快速、慢速两档每张图片的停留时间。范围为 0.1–60.0 秒，最小步长 0.1 秒，快速档必须小于慢速档。
      </p>
      <p v-if="slideshowError" class="banner error">{{ slideshowError }}</p>
      <p v-if="slideshowNotice" class="banner">{{ slideshowNotice }}</p>
      <div class="slideshow-form">
        <label class="slideshow-field" for="slideshow-fast">
          <span>快速档</span>
          <input
            id="slideshow-fast"
            v-model="slideshowFast"
            class="input slideshow-input"
            type="number"
            min="0.1"
            max="60"
            step="0.1"
            inputmode="decimal"
          />
          <span class="dim">秒</span>
        </label>
        <label class="slideshow-field" for="slideshow-slow">
          <span>慢速档</span>
          <input
            id="slideshow-slow"
            v-model="slideshowSlow"
            class="input slideshow-input"
            type="number"
            min="0.1"
            max="60"
            step="0.1"
            inputmode="decimal"
          />
          <span class="dim">秒</span>
        </label>
        <div class="slideshow-actions">
          <button
            class="btn btn-primary"
            type="button"
            :disabled="slideshowSaving"
            @click="saveSlideshowSettings"
          >
            {{ slideshowSaving ? '保存中…' : '保存' }}
          </button>
          <button class="btn" type="button" @click="resetSlideshowSettings">恢复默认</button>
        </div>
      </div>
    </section>

    <section class="panel">
      <div class="panel-head"><h2>时间解析规则</h2></div>
      <table class="data-table">
        <thead>
          <tr><th>名称</th><th>正则</th><th class="prio-col">优先级</th><th class="actions-col">操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="rule in rules" :key="rule.id">
            <td>{{ rule.name }}</td>
            <td class="mono ellipsis" :title="rule.pattern">{{ rule.pattern }}</td>
            <td class="dim">{{ rule.priority }}</td>
            <td class="actions">
              <button class="btn btn-sm" @click="toggleRule(rule)">
                {{ rule.enabled ? '禁用' : '启用' }}
              </button>
              <button class="btn btn-sm btn-danger" @click="deleteRule(rule)">删除</button>
            </td>
          </tr>
        </tbody>
      </table>

      <div class="rule-form">
        <input v-model="ruleForm.name" class="input" placeholder="规则名" />
        <input v-model="ruleForm.pattern" class="input grow mono" placeholder="正则（命名组 year/month/day/hour/minute/second）" />
        <input v-model.number="ruleForm.priority" class="input prio-input" type="number" min="1" max="10000" />
        <button class="btn btn-primary" :disabled="busy" @click="addRule">添加规则</button>
      </div>

      <div class="rule-form">
        <input v-model="testPattern" class="input grow mono" placeholder="测试正则" />
        <input v-model="testFilename" class="input" placeholder="文件名" />
        <button class="btn" @click="runTest">测试</button>
      </div>
      <p v-if="testError" class="banner error">{{ testError }}</p>
      <p v-if="testResult" class="hint">
        <template v-if="testResult.matched">匹配成功，解析结果：<strong>{{ testResult.takenAt }}</strong></template>
        <template v-else>未匹配</template>
      </p>
    </section>

    <Teleport to="body">
      <div v-if="shutdownRequested" class="shutdown-mask">
        <div class="shutdown-card">
          <h2>服务已关闭</h2>
          <p>现在可以关闭此页面。下次使用请重新启动 iphoto。</p>
        </div>
      </div>
    </Teleport>
  </PageShell>
</template>

<style scoped>
.kv {
  display: grid;
  grid-template-columns: 72px 1fr;
  gap: 6px 12px;
  margin: 0;
  font-size: 13px;
}

.kv dt {
  color: var(--text-dim);
}

.kv dd {
  margin: 0;
  overflow-wrap: anywhere;
}

/* 关闭服务按钮并入运行信息标题行；窄屏时折到标题下方并占满整行。 */
.run-info-head {
  flex-wrap: wrap;
}

.shutdown-button {
  flex: 0 0 auto;
  margin-left: auto;
}

@media (max-width: 767px) {
  .run-info-head {
    align-items: stretch;
    flex-direction: column;
  }

  .shutdown-button {
    width: 100%;
    margin-left: 0;
  }
}

.prio-col {
  width: 80px;
}

.actions-col {
  width: 150px;
}

.rule-form {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 10px;
}

.slideshow-hint {
  margin-top: 0;
}

.slideshow-form {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 12px;
  margin-top: 12px;
}

.slideshow-field {
  display: flex;
  align-items: center;
  gap: 7px;
  color: var(--text-dim);
  font-size: 13px;
}

.slideshow-input {
  width: 92px;
}

.slideshow-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.prio-input {
  width: 90px;
}

.mono.input {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
}

.shutdown-mask {
  position: fixed;
  inset: 0;
  z-index: 100003;
  display: grid;
  place-items: center;
  background: rgba(8, 9, 12, 0.78);
}

.shutdown-card {
  width: min(420px, 90vw);
  padding: 22px 24px;
  border: 1px solid var(--border);
  border-radius: 14px;
  background: var(--bg-elevated);
  text-align: center;
}

.shutdown-card h2 {
  margin: 0 0 8px;
  font-size: 18px;
}

.shutdown-card p {
  margin: 0 0 16px;
  color: var(--text-dim);
  font-size: 13px;
}

</style>
