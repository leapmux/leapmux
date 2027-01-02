import type { DescMessage, MessageInitShape, MessageShape } from '@bufbuild/protobuf'
import type { Request, Response } from '@playwright/test'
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

/** The message of a request, in the format that the app chose: the app opens a channel with binary protobuf. */
export function requestMessage<T extends DescMessage>(schema: T, request: Request): MessageShape<T> {
  return decodeConnectMessage(schema, request.postDataBuffer() ?? new Uint8Array(), request.headers()['content-type'])
}

/** The message of a response, in the format of its request. */
export async function responseMessage<T extends DescMessage>(schema: T, response: Response): Promise<MessageShape<T>> {
  return decodeConnectMessage(schema, await response.body(), response.headers()['content-type'])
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
