'use strict';

// Schedule from completion, never from the start of the last request.
// Callers translate their own errors and invalidate pending reads on unmount.
function pollVisible(read, delay, page = document, clock = globalThis) {
  let closed = false,
    running = false,
    first = true,
    timer;
  async function run() {
    if (running || closed || page.hidden) return;
    running = true;
    try {
      await read(first);
    } finally {
      running = first = false;
      if (!closed && !page.hidden) timer = clock.setTimeout(run, delay);
    }
  }
  function changed() {
    clock.clearTimeout(timer);
    if (!page.hidden) void run();
  }
  page.addEventListener('visibilitychange', changed);
  void run();
  return () => {
    closed = true;
    page.removeEventListener('visibilitychange', changed);
    clock.clearTimeout(timer);
  };
}
module.exports = { pollVisible };
