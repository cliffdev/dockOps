import { defineStore } from 'pinia'
import { ref } from 'vue'

export const useFilterStore = defineStore('filter', () => {
  const keyword = ref('')
  const node = ref('')
  const status = ref('')
  const page = ref(1)

  function reset() {
    keyword.value = ''
    node.value = ''
    status.value = ''
    page.value = 1
  }

  return { keyword, node, status, page, reset }
})
