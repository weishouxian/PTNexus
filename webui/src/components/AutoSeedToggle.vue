<template>
  <span class="as-toggle" :class="{ 'as-toggle--block': block }">
    <el-button
      :size="size"
      :type="modelValue ? 'primary' : ''"
      :class="['as-toggle__btn', modelValue ? 'is-on' : 'is-idle']"
      @click="emitValue(true)"
    >
      {{ onText }}
    </el-button>
    <el-button
      :size="size"
      :type="modelValue ? '' : 'info'"
      :class="['as-toggle__btn', modelValue ? 'is-idle' : 'is-off']"
      @click="emitValue(false)"
    >
      {{ offText }}
    </el-button>
  </span>
</template>

<script setup lang="ts">
// 自动发种里的二态开关：用「开启 / 关闭」两个按钮代替 el-switch。
// 说明：开关语义统一由父组件的 v-model 决定（例如「下载」传的是 !auto_pause），
// 本组件只负责渲染与回传布尔值，不做任何业务映射。
const props = withDefaults(
  defineProps<{
    modelValue: boolean
    onText?: string
    offText?: string
    size?: 'small' | 'default'
    block?: boolean
  }>(),
  { onText: '开启', offText: '关闭', size: 'small', block: false },
)

const emit = defineEmits<{ (e: 'update:modelValue', value: boolean): void }>()

const emitValue = (value: boolean) => {
  if (value === props.modelValue) return
  emit('update:modelValue', value)
}
</script>

<style scoped>
.as-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.as-toggle--block {
  display: flex;
}
.as-toggle__btn {
  min-width: 52px;
  margin-left: 0 !important;
}
/* 未选中：白底 + 灰边 + 次要文字色。不能用 plain —— Element Plus 的 plain
   会给按钮铺一层浅色底，和实心选中态并排看就成了「两个都高亮」。 */
.as-toggle__btn.is-idle,
.as-toggle__btn.is-idle:hover,
.as-toggle__btn.is-idle:focus {
  color: var(--el-text-color-secondary);
  background-color: var(--el-fill-color-blank);
  border-color: var(--el-border-color);
}
/* 选中态：实心。开启用主色，关闭用中性灰，语义上明确区分「当前生效的是哪一个」。 */
.as-toggle__btn.is-on,
.as-toggle__btn.is-on:hover,
.as-toggle__btn.is-on:focus {
  color: #fff;
  background-color: var(--el-color-primary);
  border-color: var(--el-color-primary);
}
.as-toggle__btn.is-off,
.as-toggle__btn.is-off:hover,
.as-toggle__btn.is-off:focus {
  color: #fff;
  background-color: var(--el-color-info);
  border-color: var(--el-color-info);
}
</style>
