export function flattenMenu(items) {
  return items.flatMap((item) => item.hidden ? [] : [item, ...flattenMenu(item.children || [])])
}
