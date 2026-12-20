// Used by Next and by the static export. The parent owns the current project,
// the lifetime of each editor and the panel's native confirmation dialog.
function createEditorRoute({ React, Button, Modal, Input }) {
  const h = React.createElement;
  function Editor({ tag, project, hasChanges, children }) {
    const el = React.useRef(null);
    const pending = React.useRef(null);
    const [question, setQuestion] = React.useState(null);
    const [answer, setAnswer] = React.useState('');
    const finish = React.useCallback((yes) => {
      const done = pending.current;
      pending.current = null;
      setQuestion(null);
      done?.(yes);
    }, []);
    React.useLayoutEffect(() => {
      if (typeof hasChanges === 'boolean') el.current.dirty = hasChanges;
    }, [hasChanges]);
    React.useLayoutEffect(() => {
      const host = el.current;
      host.confirmAction = (message, action, verify = '', danger = false) => {
        if (pending.current || !host.isConnected || sessionStorage.getItem('axo.workspace') !== project)
          return Promise.resolve(false);
        return new Promise((resolve) => {
          pending.current = (yes) =>
            resolve(yes && host.isConnected && sessionStorage.getItem('axo.workspace') === project);
          setAnswer('');
          setQuestion({ message, action, verify, danger });
        });
      };
      // Project changes and Next links can unmount the element without
      // beforeunload. Keep the form in memory until the operator agrees.
      const current = location.href;
      const savedState = history.state;
      const index = window.navigation?.currentEntry?.index;
      let leaving = false;
      const dirty = () => !leaving && host.isConnected && !!(host.dirty || host.saving);
      const warning = 'На странице есть несохранённые изменения. При выходе они будут потеряны.';
      const proceed = async (resume) => {
        if (await host.confirmAction(warning, 'Уйти без сохранения', '', true)) {
          leaving = true;
          resume();
          setTimeout(() => {
            leaving = false;
          }, 0);
        }
      };
      function click(e) {
        if (
          !dirty() ||
          e.defaultPrevented ||
          e.button !== 0 ||
          e.ctrlKey ||
          e.metaKey ||
          e.shiftKey ||
          e.altKey
        )
          return;
        const link = e.target.closest?.('a[href]');
        if (
          !link ||
          link.hasAttribute('download') ||
          (link.target && link.target !== '_self') ||
          link.origin !== location.origin ||
          (link.pathname === location.pathname && link.search === location.search)
        )
          return;
        e.preventDefault();
        e.stopImmediatePropagation();
        void proceed(() => {
          if (link.isConnected) link.click();
        });
      }
      function change(e) {
        if (!dirty()) return;
        e.preventDefault();
        void proceed(e.detail);
      }
      function unload(e) {
        if (!dirty()) return;
        e.preventDefault();
        e.returnValue = '';
      }
      function back(e) {
        if (!dirty() || location.pathname === new URL(current).pathname) return;
        if (window.confirm(warning)) return;
        e.stopImmediatePropagation();
        const pos = window.navigation?.currentEntry?.index;
        if (Number.isInteger(index) && Number.isInteger(pos) && index !== pos) history.go(index - pos);
        else history.pushState(savedState, '', current);
      }
      document.addEventListener('click', click, true);
      window.addEventListener('axottle:leave-editor', change);
      window.addEventListener('beforeunload', unload);
      window.addEventListener('popstate', back, true);
      return () => {
        document.removeEventListener('click', click, true);
        window.removeEventListener('axottle:leave-editor', change);
        window.removeEventListener('beforeunload', unload);
        window.removeEventListener('popstate', back, true);
        delete host.confirmAction;
        pending.current?.(false);
        pending.current = null;
      };
    }, [project]);
    return h(
      React.Fragment,
      null,
      h(tag, { ref: el, 'data-project': project }, children),
      question &&
        h(
          Modal,
          {
            open: true,
            size: 'sm',
            title: question.action,
            onClose: () => finish(false),
            footer: h(
              React.Fragment,
              null,
              h(
                Button,
                { variant: 'outline', onClick: () => finish(false) },
                question.action === 'Уйти без сохранения' ? 'Остаться' : 'Отмена',
              ),
              h(
                Button,
                {
                  variant: question.danger ? 'danger' : 'primary',
                  disabled: !!question.verify && answer.trim() !== question.verify,
                  onClick: () => finish(!question.verify || answer.trim() === question.verify),
                },
                question.action,
              ),
            ),
          },
          h('p', { className: 'text-sm leading-relaxed' }, question.message),
          question.verify
            ? h(
                'label',
                { className: 'block mt-4 text-sm break-all' },
                'Введите домен ' + question.verify,
                h(Input, { value: answer, autoComplete: 'off', onChange: (e) => setAnswer(e.target.value) }),
              )
            : null,
        ),
    );
  }
  return Editor;
}

// The exported app invalidates the previous workspace signal immediately
// before committing the next ID. Subscribe again after that synchronous change.
function exportedPage(tag, require) {
  // Route chunks may be registered before the shared layout is loaded.
  // Resolve host modules on first render, after Next has loaded the layout.
  let page;
  return function Route() {
    page ??= bindEditor(tag, require);
    return require(0x2f53).createElement(page);
  };
}
function bindEditor(tag, require) {
  const React = require(0x2f53);
  const current = require(0x97e4).vA;
  const Editor = createEditorRoute({
    React,
    Button: require(0x419f).$,
    Modal: require(0x17683).lG,
    Input: require(0x11449).pd,
  });
  const snapshot = () => current().id || '';
  function subscribe(notify) {
    let active = true,
      signal = current().signal;
    const replace = () =>
      queueMicrotask(() => {
        if (!active) return;
        signal = current().signal;
        signal.addEventListener('abort', replace, { once: true });
        notify();
      });
    signal.addEventListener('abort', replace, { once: true });
    return () => {
      active = false;
      signal.removeEventListener('abort', replace);
    };
  }
  return function Page() {
    const project = React.useSyncExternalStore(subscribe, snapshot, snapshot);
    return project ? React.createElement(Editor, { key: project, project, tag }) : null;
  };
}
module.exports = { createEditorRoute, exportedPage };
