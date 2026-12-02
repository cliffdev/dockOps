export interface PullPayload {
  node_id: number
  ref: string
  registry_id?: number
}

// Builds the /images/pull body. Credentials never travel from the browser —
// only a registry id; the server resolves and decrypts the stored token.
export function buildPullPayload(nodeID: number, ref: string, registryID: number | null): PullPayload {
  const payload: PullPayload = { node_id: nodeID, ref }
  if (registryID) payload.registry_id = registryID
  return payload
}
