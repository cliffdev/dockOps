import { ref } from 'vue'

export interface Toast {
  id: number
  type: 'success' | 'error' | 'warning' | 'info'
  message: string
}

// Global toast bus — any component imports pushToast; Toaster renders the
// list. (Phase 4.3: previously Toaster was dead code and pages used
// alert()/local hacks.)
const toasts = ref<Toast[]>([])
let nextId = 1

export function pushToast(type: Toast['type'], message: string) {
  const id = nextId++
  toasts.value.push({ id, type, message })
  setTimeout(() => {
    toasts.value = toasts.value.filter((t) => t.id !== id)
  }, 3200)
}

export function success(msg: string) { pushToast('success', msg) }
export function error(msg: string) { pushToast('error', msg) }
export function warning(msg: string) { pushToast('warning', msg) }
export function info(msg: string) { pushToast('info', msg) }

export function useToasts() {
  return toasts
}
