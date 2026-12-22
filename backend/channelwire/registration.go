package channelwire

// NothingToRecoverHeader marks the refusal of a Worker registration that proves
// that the Hub holds nothing for the attempt: it never registered the attempt,
// or the Worker of the attempt is gone for good. The Worker can then delete the
// record of the attempt, which holds its private keys.
//
// The Connect code alone does not prove it. A reverse proxy in front of the Hub
// can answer with the same code, and that answer can follow a registration
// whose response was lost.
const NothingToRecoverHeader = "Leapmux-Nothing-To-Recover"
