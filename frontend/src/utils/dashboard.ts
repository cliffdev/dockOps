// H11: dashboard stat helpers. Counters come from the backend's whole-set
// totals; image cache uses the real `size_mb` column.
export interface ContainerCounts {
  total: number
  running: number
  stopped: number
}

export function containerCounts(res: any): ContainerCounts {
  return {
    total: Number(res?.total ?? 0),
    running: Number(res?.running ?? 0),
    stopped: Number(res?.stopped ?? 0),
  }
}

export function imageCacheGB(rows: any[] | undefined): number {
  if (!rows || !Array.isArray(rows)) return 0
  const mb = rows.reduce((sum, img) => sum + Number(img?.size_mb ?? 0), 0)
  return mb / 1024
}
