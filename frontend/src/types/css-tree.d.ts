// CSS Tree exports these entry points, but @types/css-tree only describes the root.
declare module 'css-tree/parser' {
  export { parse as default } from 'css-tree'
}

declare module 'css-tree/generator' {
  export { generate as default } from 'css-tree'
}

declare module 'css-tree/tokenizer' {
  export { tokenize, tokenTypes } from 'css-tree'
}
