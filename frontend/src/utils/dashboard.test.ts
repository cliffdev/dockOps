import { describe, expect, it } from 'vitest'
import { containerCounts, imageCacheGB } from './dashboard'

// H11: dashboard counters must use backend totals (not the first page) and
// the real image field `size_mb`.
describe('dashboard stats', () => {
  it('uses backend totals instead of page items', () => {
    const res = {
      total: 12,
      running: 10,
      stopped: 2,
      items: [{}, {}, {}, {}, {}, {}, {}, {}], // first page only
    }
    expect(containerCounts(res)).toEqual({ total: 12, running: 10, stopped: 2 })
  })

  it('sums image cache from size_mb', () => {
    const rows = [{ size_mb: 1024 }, { size_mb: 512 }]
    expect(imageCacheGB(rows)).toBe(1.5)
  })

  it('ignores missing/legacy size fields safely', () => {
    expect(imageCacheGB([{ size: 1048576 }, {}])).toBe(0)
    expect(imageCacheGB(undefined as any)).toBe(0)
  })
})
