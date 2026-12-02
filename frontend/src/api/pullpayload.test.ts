import { describe, expect, it } from 'vitest'
import { buildPullPayload } from './pullpayload'

describe('image pull payload', () => {
  it('omits registry_id for anonymous pulls', () => {
    const p = buildPullPayload(3, 'nginx:1.25', null)
    expect(p).toEqual({ node_id: 3, ref: 'nginx:1.25' })
  })

  it('includes registry_id when a private registry is selected', () => {
    const p = buildPullPayload(3, 'team/app:v1', 7)
    expect(p).toEqual({ node_id: 3, ref: 'team/app:v1', registry_id: 7 })
    // credentials themselves must never be part of the payload
    expect(JSON.stringify(p)).not.toContain('token')
    expect(JSON.stringify(p)).not.toContain('password')
  })
})
