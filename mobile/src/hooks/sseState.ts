// Shared state to coordinate between global SSE and session SSE.
// When session SSE is active, global SSE should pause.

let _sessionSSEActive = false;

export function setSessionSSEActive(active: boolean): void {
  _sessionSSEActive = active;
}

export function isSessionSSEActive(): boolean {
  return _sessionSSEActive;
}
