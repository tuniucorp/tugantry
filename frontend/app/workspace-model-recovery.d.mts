export function loadModelCompatibleWorkspace(read: () => Promise<Response>, update: () => Promise<Response>, onUpdating: () => void): Promise<{response: Response; updated: boolean}>;
