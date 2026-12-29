export function flattenMenu(items) {
  return items.flatMap((item) => item.hidden ? [] : [item, ...flattenMenu(item.children || [])])
}

// The combined view inherits access from the individual libraries.
export function workspaceMenu(items) {
  const visible = items.filter(item => !item.hidden)
  const names = new Set(flattenMenu(visible).map(item => item.name))
  if (!names.has('resources') && (names.has('datasets') || names.has('models'))) {
    visible.push({ name: 'resources', meta: { title: '资源库', icon: 'Box' } })
  }
  return visible
}
