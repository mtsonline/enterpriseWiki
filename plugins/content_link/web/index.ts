// The link element (content.link): the editor chooses where the entry
// leads, a page of the wiki or an address on the internet. Readers are
// taken there by the page view of the core (ElementView.link).
import { elementSelect, field, h, mount, registerEditor, select, t, textInput, type EditorInstance } from '@ewiki/coreplugin';

interface LinkBody { element_id?: number; url?: string }

function createEditor(container: HTMLElement, raw: unknown): EditorInstance {
  const b = (raw ?? {}) as LinkBody;
  let id = Number(b.element_id) || 0;
  const kind = select([
    { value: 'page', label: t('content.link.kind_page') },
    { value: 'url', label: t('content.link.kind_url') },
  ], b.url ? 'url' : 'page');
  const url = textInput({ type: 'url', value: b.url ?? '', placeholder: 'https://', maxlength: 2048, autocomplete: 'url' });
  const pageBox = h('div');
  const urlBox = field(t('content.link.url'), url, { help: t('content.link.url_help') });
  void elementSelect({ selected: id, onChange: (v) => { id = v; } }).then((s) => pageBox.append(s.el));
  const show = () => {
    pageBox.hidden = kind.value !== 'page';
    urlBox.hidden = kind.value !== 'url';
  };
  kind.addEventListener('change', show);
  show();
  mount(container, h('div', { class: 'ewo-editor' }, h('fieldset', null, h('legend', null, t('content.link.target')),
    h('p', { class: 'ew-help' }, t('content.link.help')), field(t('content.link.target'), kind), pageBox, urlBox)));
  return { getBody: () => (kind.value === 'url' ? { url: url.value.trim() } : { element_id: id }) };
}

export function register(): void {
  registerEditor('content.link', createEditor);
}
