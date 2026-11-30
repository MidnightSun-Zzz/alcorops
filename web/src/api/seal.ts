import { x25519 } from '@noble/curves/ed25519.js'
import { gcm } from '@noble/ciphers/aes.js'
import { hkdf } from '@noble/hashes/hkdf.js'
import { sha256 } from '@noble/hashes/sha2.js'

// Mirrors internal/server/api/seal.go. Pure JS because crypto.subtle is unavailable over plain HTTP.
export const SEALED_CONTENT_TYPE = 'application/vnd.alcorops.sealed+json'
export const SEAL_ERROR_CODE = 'seal_invalid'
const SEAL_INFO = 'alcorops-seal-v1'

export interface SealChallenge {
  kid: string
  public_key: string
  nonce: string
  expires_at: string
}

const encoder = new TextEncoder()

function toB64url(bytes: Uint8Array): string {
  let bin = ''
  for (const b of bytes) bin += String.fromCharCode(b)
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function fromB64url(s: string): Uint8Array {
  const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/'))
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

function concat(a: Uint8Array, b: Uint8Array): Uint8Array {
  const out = new Uint8Array(a.length + b.length)
  out.set(a, 0)
  out.set(b, a.length)
  return out
}

// The server authenticates against the decoded request path, so compute it the same way.
export function sealPath(path: string): string {
  const pathname = path.split('?')[0].split('#')[0]
  return decodeURIComponent(pathname)
}

export function sealBody(ch: SealChallenge, method: string, path: string, body: unknown): string {
  const serverPub = fromB64url(ch.public_key)
  const eph = x25519.utils.randomSecretKey()
  const epk = x25519.getPublicKey(eph)
  const shared = x25519.getSharedSecret(eph, serverPub)
  const key = hkdf(sha256, shared, concat(epk, serverPub), encoder.encode(SEAL_INFO), 32)
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const aad = encoder.encode(`${SEAL_INFO}\n${ch.kid}\n${method.toUpperCase()}\n${sealPath(path)}`)
  const inner = encoder.encode(JSON.stringify({ nonce: ch.nonce, body: body ?? null }))
  const ct = gcm(key, iv, aad).encrypt(inner)
  return JSON.stringify({ v: 1, kid: ch.kid, epk: toB64url(epk), iv: toB64url(iv), ct: toB64url(ct) })
}
