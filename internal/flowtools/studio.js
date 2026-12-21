// Named integration points for the source editor. No tab discovery, global
// click handler or MutationObserver is needed for editor state on this route.
const studioPanels = {
  config: cfgApi,
  summary: cfgPresetSummary,
  manual(id) {
    if (poolReview.key !== project() + '/' + id) return;
    poolReview.manual = poolReview.key;
    clearTimeout(poolReview.expire);
    poolReview.expire = setTimeout(() => { poolReview.manual = ''; }, 2500);
  },
  mount(parent, kind, id, workspace) {
    if (!workspace || workspace !== project() || (location.pathname.match(flowPath)?.[1] !== id && location.pathname.replace(/\/$/,'') !== '/new/node-groups/'+id)) return;
    const box = element('section', '', kind === 'xrayjson' ? 'xj-card' : 'axo-ext-card axo-pool-geo-panel');
    if (kind === 'xrayjson') {
      parent.append(box);
      void pointEditor(box, id);
    } else if (kind === 'geo') {
      parent.append(box);
      box.dataset.axoPoolGeoPanel = id;
      return renderPoolGeo(box, id, opsScope(box));
    } else if (kind === 'rollout') {
      const button = flowButton(flowText('Связанные Flow','Linked flows'), 'outline');
      poolReview.button = button;
      poolReview.key = button.dataset.poolRollout = workspace + '/' + id;
      button.onclick = () => loadPoolReview(id, button, true);
      parent.append(button);
      void loadPoolReview(id, button, false);
      return () => {
        if (poolReview.button !== button) return;
        clearTimeout(poolReview.timer);
        clearTimeout(poolReview.expire);
        poolReview.seq++;
        poolReview.key = poolReview.manual = '';
        poolReview.button = null;
      };
    }
  },
};
