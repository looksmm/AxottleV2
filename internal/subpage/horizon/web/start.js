// Start the single same-origin request while the browser downloads the UI.
const pageSettings = (async () => {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 12000);
  try {
    const response = await fetch('/assets/.app-config-v2.json', {
      cache: 'no-store',
      credentials: 'same-origin',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      signal: controller.signal,
    });
    if (response.ok) return await response.json();
  } catch {
    // A timed-out session can be renewed by reloading this document.
  } finally {
    clearTimeout(timer);
  }
  return null;
})();
