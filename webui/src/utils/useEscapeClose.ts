import { onBeforeUnmount, watch } from 'vue'

function isVisibleElement(el: HTMLElement): boolean {
  const style = getComputedStyle(el)
  return (
    style.display !== 'none' &&
    style.visibility !== 'hidden' &&
    Number(style.opacity) > 0
  )
}

/**
 * 判断当前是否有优先级更高的浮层（Element Plus 弹框/抽屉/下拉、自定义日志弹框等）压在目标弹框上面。
 * 有的话 Esc 应该交给上层处理，避免一次按键连关两层。
 */
function hasBlockingOverlay(): boolean {
  const overlays = Array.from(
    document.querySelectorAll<HTMLElement>(
      '.el-overlay, .el-select__popper, .el-dropdown__popper, .el-picker__popper, .el-cascader__dropdown',
    ),
  )
  if (overlays.some(isVisibleElement)) return true

  // 自定义浮层：日志查看 / 抓取进度
  if (document.querySelector('.log-viewer, .log-progress-overlay')) return true

  return false
}

/**
 * 为非 Element Plus 的自定义弹窗提供 Esc 关闭能力。
 * 仅在弹窗可见时监听，关闭或组件卸载时自动移除监听。
 */
export function useEscapeClose(getVisible: () => boolean, onClose: () => void): void {
  const handleKeydown = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || event.defaultPrevented) return
    if (!getVisible()) return
    if (hasBlockingOverlay()) return
    event.preventDefault()
    onClose()
  }

  watch(
    getVisible,
    (visible) => {
      if (visible) window.addEventListener('keydown', handleKeydown)
      else window.removeEventListener('keydown', handleKeydown)
    },
    { immediate: true },
  )

  onBeforeUnmount(() => {
    window.removeEventListener('keydown', handleKeydown)
  })
}
