import type { DescMessage, MessageInitShape, MessageShape } from '@bufbuild/protobuf'
import { create, fromBinary, fromJsonString, toBinary, toJsonString } from '@bufbuild/protobuf'

export function isConnectJson(contentType: string | undefined): boolean {
  return contentType?.includes('json') ?? false
}

export function decodeConnectMessage<T extends DescMessage>(
  schema: T,
  body: Buffer | Uint8Array,
  contentType: string | undefined,
): MessageShape<T> {
  return isConnectJson(contentType)
    ? fromJsonString(schema, Buffer.from(body).toString('utf8'))
    : fromBinary(schema, body instanceof Uint8Array ? body : new Uint8Array(body))
}

export function encodeConnectMessage<T extends DescMessage>(
  schema: T,
  message: MessageShape<T> | MessageInitShape<T>,
  contentType: string | undefined,
): string | Buffer {
  const value = '$typeName' in message ? message as MessageShape<T> : create(schema, message as MessageInitShape<T>)
  return isConnectJson(contentType)
    ? toJsonString(schema, value)
    : Buffer.from(toBinary(schema, value))
}
