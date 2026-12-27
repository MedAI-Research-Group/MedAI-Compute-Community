import { marked } from 'marked'

const markdownTags = new Set([
  'a', 'blockquote', 'br', 'code', 'del', 'em', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'hr',
  'li', 'ol', 'p', 'pre', 'strong', 'table', 'tbody', 'td', 'th', 'thead', 'tr', 'ul'
])

export function renderMarkdown(source) {
  const parsed = document.createElement('template')
  parsed.innerHTML = marked.parse(source, { gfm: true })
  for (const element of parsed.content.querySelectorAll('*')) {
    const tag = element.localName
    if (!markdownTags.has(tag) || element.namespaceURI !== 'http://www.w3.org/1999/xhtml') {
      element.remove()
      continue
    }
    const href = tag === 'a' ? element.getAttribute('href') : null
    for (const attribute of Array.from(element.attributes)) element.removeAttribute(attribute.name)
    if (href && /^(https?:\/\/|mailto:|#)/i.test(href)) {
      element.setAttribute('href', href)
      element.setAttribute('target', '_blank')
      element.setAttribute('rel', 'noopener noreferrer')
    }
  }
  return parsed.innerHTML
}

const maxRows = 250
const maxColumns = 60

export function parseTable(content, separator) {
  const text = content.replace(/^\uFEFF/, '')
  if (!text) return { rows: [], columns: 0, limited: false }
  const rows = []
  let row = []
  let field = ''
  let columns = 0
  let quoted = false
  let limited = false
  function pushField() {
    if (row.length < maxColumns) row.push(field)
    else limited = true
    field = ''
  }
  function pushRow() {
    pushField()
    columns = Math.max(columns, row.length)
    rows.push(row)
    row = []
  }
  for (let i = 0; i < text.length; i++) {
    const char = text[i]
    if (quoted) {
      if (char === '"' && text[i + 1] === '"') {
        field += '"'
        i++
      } else if (char === '"') quoted = false
      else field += char
    } else if (char === '"' && field === '') quoted = true
    else if (char === separator) pushField()
    else if (char === '\n' || char === '\r') {
      if (char === '\r' && text[i + 1] === '\n') i++
      pushRow()
      if (rows.length === maxRows) return { rows, columns, limited: limited || i < text.length - 1 }
    } else field += char
  }
  if (row.length || field !== '' || !/[\r\n]$/.test(text)) pushRow()
  return { rows, columns, limited }
}
