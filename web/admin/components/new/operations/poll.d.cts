export function pollVisible(
  read: (first: boolean) => Promise<void>,
  delay: number,
  page?: Document,
  clock?: Pick<typeof globalThis, 'setTimeout' | 'clearTimeout'>,
): () => void;
