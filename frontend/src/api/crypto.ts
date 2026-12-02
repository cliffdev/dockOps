import { api } from '@/api/client'

// ─── RSA-OAEP password transport ──────────────────────────────
// The browser fetches the server's public key (GET /auth/pubkey) and
// encrypts the password before POST /auth/login — passwords never
// travel in clear text over the wire (only TLS protects transport).

let pubKeyPromise: Promise<CryptoKey> | null = null

// importKey wants DER (Uint8Array), not PEM — strip the PEM envelope.
function pemToDer(pem: string): Uint8Array {
  const b64 = pem
    .replace(/-----BEGIN PUBLIC KEY-----/, '')
    .replace(/-----END PUBLIC KEY-----/, '')
    .replace(/\s+/g, '')
  const bin = atob(b64)
  const bytes = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
  return bytes
}

// The key is process-cached: multiple logins in one session reuse it.
// The server generates a fresh key per restart, and the cache dies with
// the page, so a stale key after restart simply triggers a refetch —
// we never hold a key the server no longer has.
async function getServerPubKey(): Promise<CryptoKey> {
  if (pubKeyPromise) return pubKeyPromise
  pubKeyPromise = (async () => {
    const res = await api.get<{ public_key: string }>('/api/v1/auth/pubkey')
    const key = await crypto.subtle.importKey(
      'spki',
      pemToDer(res.data.public_key) as unknown as Parameters<typeof crypto.subtle.importKey>[1],
      { name: 'RSA-OAEP', hash: 'SHA-256' },
      false,
      ['encrypt'],
    )
    return key as CryptoKey
  })()
  try {
    await pubKeyPromise
  } catch {
    pubKeyPromise = null // refetch on next attempt
    throw new Error('无法获取服务器公钥，请稍后重试')
  }
  return pubKeyPromise
}

// Encrypt a UTF-8 password with RSA-OAEP-SHA256; returns base64 ciphertext
// sent as login payload's encrypted_password.
export async function encryptPassword(password: string): Promise<string> {
  const key = await getServerPubKey()
  const data = new TextEncoder().encode(password)
  const buf = await crypto.subtle.encrypt({ name: 'RSA-OAEP' }, key, data)
  const bytes = new Uint8Array(buf)
  let bin = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.slice(i, i + chunk))
  }
  return btoa(bin)
}

export function hasSubtleCrypto(): boolean {
  return typeof crypto !== 'undefined' && typeof crypto.subtle?.encrypt === 'function'
}
