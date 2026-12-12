<template>
  <!--
    移动端筛选折叠壳：
    - 桌面端 (.is-mobile=false)：根与 body 都是 display:contents，slot 内容直接参与父级 flex 布局，视觉与改造前完全一致。
    - 移动端：默认折叠，只显示一条「筛选条件」按钮；展开后控件纵向铺满。
    - icon-only：折叠头收成一个小图标按钮（和卡片标题同一行），适合「标题 + 筛选」并排的卡片头；
      展开时整块撑满一行，图标贴右、面板在下。
    纯样式差异走 mobile-responsive.scss 的媒体查询，这里只用 isMobile 决定要不要渲染折叠头。
  -->
  <div
    class="mobile-filter"
    :class="{ 'is-mobile': isMobile, 'is-open': open, 'is-icon': iconOnly }"
  >
    <button
      v-if="isMobile"
      type="button"
      class="mobile-filter__toggle"
      :class="{ 'is-active': iconOnly && !!hint }"
      :aria-expanded="open"
      :aria-label="toggleAriaLabel"
      :title="toggleAriaLabel"
      @click="open = !open"
    >
      <template v-if="iconOnly">
        <el-icon class="mobile-filter__icon"><Filter /></el-icon>
        <span v-if="hint" class="mobile-filter__dot" />
      </template>
      <template v-else>
        <el-icon class="mobile-filter__arrow"><ArrowDown /></el-icon>
        <span class="mobile-filter__label">{{ open ? '收起筛选' : label }}</span>
        <span v-if="!open && hint" class="mobile-filter__hint">{{ hint }}</span>
      </template>
    </button>
    <div v-show="!isMobile || open" class="mobile-filter__body">
      <slot />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowDown, Filter } from '@element-plus/icons-vue'
import { useIsMobile } from '@/utils/useIsMobile'

const props = withDefaults(
  defineProps<{
    /** 折叠头文案 */
    label?: string
    /** 折叠时右侧的提示（如「已筛 2 项」）；icon-only 模式下非空即在图标右上角标点，表示有筛选生效 */
    hint?: string
    /** 折叠头只显示一个图标（不占整行），用于卡片标题与筛选并排的场景 */
    iconOnly?: boolean
  }>(),
  { label: '筛选条件', hint: '', iconOnly: false }
)

/** 展开状态双向绑定：父组件需要据此决定卡片头是否换行 */
const open = defineModel<boolean>('open', { default: false })

const isMobile = useIsMobile()

const toggleAriaLabel = computed(() => {
  const base = open.value ? '收起筛选' : props.label
  return props.hint ? `${base}（${props.hint}）` : base
})

// 从桌面宽度切进手机宽度时回到折叠态
watch(isMobile, (mobile) => {
  if (mobile) open.value = false
})
</script>
