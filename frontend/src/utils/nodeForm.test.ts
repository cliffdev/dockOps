import { describe, expect, it } from 'vitest'
import { emptyNodeForm, nodeToForm } from './nodeForm'

// Agent-only onboarding: edit prefill carries metadata only — no SSH fields
// exist anywhere in the form.
describe('nodeToForm', () => {
  it('prefills saved metadata', () => {
    const form = nodeToForm({
      name: 'prod-01',
      env: 'prod',
      role_tag: 'web',
      note: 'primary',
    })
    expect(form.name).toBe('prod-01')
    expect(form.env).toBe('prod')
    expect(form.role_tag).toBe('web')
    expect(form.note).toBe('primary')
  })

  it('empty form has no SSH fields at all', () => {
    const form = emptyNodeForm()
    expect(form.name).toBe('')
    expect(form.env).toBe('prod')
    expect(Object.keys(form).some((k) => k.toLowerCase().includes('ssh'))).toBe(false)
  })
})
