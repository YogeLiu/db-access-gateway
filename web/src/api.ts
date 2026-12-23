export async function api<T>(path:string, init:RequestInit = {}):Promise<T> {
  const response = await fetch(path, { ...init, credentials:'same-origin', headers: { 'Content-Type':'application/json', ...(init.headers || {}) } })
  const payload = await response.json().catch(() => ({}))
  if (!response.ok) throw new Error(payload?.error?.message || `HTTP ${response.status}`)
  return payload as T
}

// Runs an action and reports its failure as a message instead of throwing.
export async function attempt(action: () => Promise<void>, onError: (message: string) => void) {
  try {
    await action()
  } catch (error) {
    onError((error as Error).message)
  }
}

// Starts an abortable request. No handler runs after the returned function is
// called, so an effect can return it as its cleanup.
export function startRequest<T>(
  run: (signal: AbortSignal) => Promise<T>,
  on: { data: (value: T) => void; error: (message: string) => void; settled?: () => void },
) {
  const controller = new AbortController()
  const live = (handle: () => void) => { if (!controller.signal.aborted) handle() }
  void run(controller.signal)
    .then((value) => live(() => on.data(value)), (error: Error) => live(() => on.error(error.message)))
    .finally(() => live(() => on.settled?.()))
  return () => controller.abort()
}
