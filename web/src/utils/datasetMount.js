export const datasetCategories = [
  { value: 'public', label: '公开数据集' },
  { value: 'private', label: '私有数据集' }
]

export function datasetCategory(reference) {
  return datasetCategories.find(({ value }) => reference.startsWith(value + ':'))?.value
}

export function datasetMountPath(reference) {
  const category = datasetCategory(reference)
  const path = category ? category + '/' + reference.slice(category.length + 1) : reference.replace(/^\.\//, '')
  return '/datasets/' + path
}
