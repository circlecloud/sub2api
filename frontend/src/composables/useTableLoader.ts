import { ref, reactive, onUnmounted, toRaw } from 'vue'
import type { BasePaginationResponse, FetchOptions } from '@/types'
import { getPersistedPageSize, setPersistedPageSize } from './usePersistedPageSize'

interface PaginationState {
  page: number
  page_size: number
  total: number
  pages: number
}

interface TableLoaderOptions<T, P> {
  fetchFn: (page: number, pageSize: number, params: P, options?: FetchOptions) => Promise<BasePaginationResponse<T>>
  initialParams?: P
  pageSize?: number
  debounceMs?: number
}

/**
 * 通用表格数据加载 Composable
 * 统一处理分页、筛选、搜索防抖和请求取消
 */
export function useTableLoader<T, P extends Record<string, any>>(options: TableLoaderOptions<T, P>) {
  const { fetchFn, initialParams, pageSize, debounceMs = 300 } = options

  const items = ref<T[]>([])
  const loading = ref(false)
  const params = reactive<P>({ ...(initialParams || {}) } as P)
  const pagination = reactive<PaginationState>({
    page: 1,
    page_size: pageSize ?? getPersistedPageSize(),
    total: 0,
    pages: 0
  })

  let abortController: AbortController | null = null
  let loadVersion = 0
  let lastAppliedLoadVersion = 0

  const isAbortError = (error: any) => {
    return error?.name === 'AbortError' || error?.code === 'ERR_CANCELED' || error?.name === 'CanceledError'
  }

  const load = async () => {
    if (abortController) {
      abortController.abort()
    }
    const currentController = new AbortController()
    const currentLoadVersion = ++loadVersion
    abortController = currentController
    loading.value = true

    try {
      const response = await fetchFn(
        pagination.page,
        pagination.page_size,
        toRaw(params) as P,
        { signal: currentController.signal }
      )

      if (currentController.signal.aborted || currentLoadVersion !== loadVersion) return

      items.value = response.items || []
      pagination.total = response.total || 0
      pagination.pages = response.pages || 0
      lastAppliedLoadVersion = currentLoadVersion
    } catch (error) {
      if (!isAbortError(error)) {
        console.error('Table load error:', error)
        throw error
      }
    } finally {
      if (abortController === currentController) {
        loading.value = false
      }
    }
  }

  const loadPreservingPage = async () => {
    const requestedLoadVersion = loadVersion + 1
    await load()
    if (loadVersion !== requestedLoadVersion || lastAppliedLoadVersion !== requestedLoadVersion) return

    const maxPage = Math.max(1, pagination.pages || 1)
    if (pagination.page <= maxPage) return

    pagination.page = maxPage
    await load()
  }

  const reload = () => {
    pagination.page = 1
    return load()
  }

  let debounceTimer: ReturnType<typeof setTimeout> | null = null

  const cancelDebouncedReload = () => {
    if (!debounceTimer) return
    clearTimeout(debounceTimer)
    debounceTimer = null
  }

  const debouncedReload = () => {
    cancelDebouncedReload()
    debounceTimer = setTimeout(() => {
      debounceTimer = null
      reload()
    }, debounceMs)
  }

  const handlePageChange = (page: number) => {
    // 确保页码在有效范围内
    const validPage = Math.max(1, Math.min(page, pagination.pages || 1))
    pagination.page = validPage
    load()
  }

  const handlePageSizeChange = (size: number) => {
    pagination.page_size = size
    pagination.page = 1
    setPersistedPageSize(size)
    load()
  }

  onUnmounted(() => {
    cancelDebouncedReload()
    abortController?.abort()
  })

  return {
    items,
    loading,
    params,
    pagination,
    load,
    loadPreservingPage,
    reload,
    debouncedReload,
    cancelDebouncedReload,
    handlePageChange,
    handlePageSizeChange
  }
}
