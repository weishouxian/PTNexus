import { onMounted, onUnmounted, ref } from 'vue'

/** 与 App.vue / mobile-responsive.scss 保持一致的断点：<=768px 视为手机 */
export const MOBILE_BREAKPOINT = 768

/**
 * 是否处于手机宽度。
 * 用途：只在「必须由 JS 决定」的地方使用（如 el-pagination 的 layout、图表是否简化），
 * 纯样式差异请走 mobile-responsive.scss 的媒体查询，避免多一处状态要同步。
 * 首帧就按当前宽度初始化，防止手机上先渲染桌面结构再跳变。
 */
export function useIsMobile(breakpoint: number = MOBILE_BREAKPOINT) {
  const read = () => typeof window !== 'undefined' && window.innerWidth <= breakpoint
  const isMobile = ref(read())

  const update = () => {
    isMobile.value = read()
  }

  onMounted(() => {
    update()
    window.addEventListener('resize', update)
  })

  onUnmounted(() => {
    window.removeEventListener('resize', update)
  })

  return isMobile
}
