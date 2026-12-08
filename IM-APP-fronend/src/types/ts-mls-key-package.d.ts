declare module 'ts-mls/keyPackage.js' {
  export function decodeKeyPackage(value: Uint8Array, offset: number): [any, number] | null
  export function encodeKeyPackage(value: any): Uint8Array
}
