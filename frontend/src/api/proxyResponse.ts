import { fromBinary } from '@bufbuild/protobuf'
import { ProxyHttpResponseSchema } from '~/generated/proto/leapmux/desktop/v1/frame_pb'

/**
 * One proxied HTTP round trip decoded from the generated protobuf response.
 */
export interface ProxyHttpResponse {
  sessionBinding?: string
  status: number
  headers: Record<string, string[]>
  body: Uint8Array<ArrayBuffer>
}

/** Decode the generated ProxyHttpResponse carried by the raw Tauri reply. */
export function decodeProxyResponse(bytes: ArrayBuffer | Uint8Array): ProxyHttpResponse {
  const decoded = fromBinary(
    ProxyHttpResponseSchema,
    bytes instanceof Uint8Array
      ? bytes
      : new Uint8Array(bytes),
  )
  return {
    status: decoded.status,
    ...(decoded.sessionBinding && { sessionBinding: decoded.sessionBinding }),
    headers: Object.fromEntries(
      Object.entries(decoded.headers).map(([name, values]) => [name, values.values]),
    ),
    // ipcBytes always supplies an ArrayBuffer-backed view. protobuf-es keeps
    // bytes fields as subarrays of that input.
    body: decoded.body as Uint8Array<ArrayBuffer>,
  }
}
