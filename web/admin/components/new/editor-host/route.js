// Used by Next and by the static export. The parent owns the current project,
// the lifetime of each editor and the panel's native confirmation dialog.
function createEditorRoute({ React, Button, Modal, Input }) {
  const h = React.createElement;
  function Editor({ tag, project }) {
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
      return () => {
        delete host.confirmAction;
        pending.current?.(false);
        pending.current = null;
      };
    }, [project]);
    return h(
      React.Fragment,
      null,
      h(tag, { ref: el, 'data-project': project }),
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
              h(Button, { variant: 'outline', onClick: () => finish(false) }, 'Отмена'),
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
