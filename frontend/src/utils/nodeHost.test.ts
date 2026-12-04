import { describe, expect, it } from 'vitest'
import { hostIPs, hostText } from './nodeHost'

describe('nodeHost', () => {
  it('splits the comma-joined host list into individual IPs', () => {
    expect(hostIPs('10.0.0.5, 192.168.1.8')).toEqual(['10.0.0.5', '192.168.1.8'])
  })

  it('trims blanks and tolerates missing values', () => {
    expect(hostIPs(' 10.0.0.5 ,, 192.168.1.8 ')).toEqual(['10.0.0.5', '192.168.1.8'])
    expect(hostIPs('')).toEqual([])
    expect(hostIPs(undefined)).toEqual([])
    expect(hostIPs(null)).toEqual([])
  })

  it('joins IPs on one line for the dashboard summary', () => {
    expect(hostText('10.0.0.5,192.168.1.8')).toBe('10.0.0.5 / 192.168.1.8')
    expect(hostText('')).toBe('')
  })
})
