export const name = 'leapmux-default-model'
export const inject = ['agentDefaultModel']

/**
 * Keep the default model of the user. `session/selectModel` saves each selected model as the default, and LeapMux
 * selects the model of an agent at every start. The replacement lasts for this process.
 */
export function apply(ctx) {
  ctx.agentDefaultModel.saveSelection = async () => {}
}
