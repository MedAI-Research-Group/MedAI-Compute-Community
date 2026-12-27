export const authLabels = { password: '仅密码', key: '仅公钥', both: '公钥 + 密码' }

export const authHints = {
  password: '使用实例密码登录，无需登记公钥。实例密码与平台登录密码相互独立。',
  key: '请先登记个人 SSH 公钥，使用对应的本机私钥登录。',
  both: '请先登记个人 SSH 公钥，连接时还需输入实例密码。实例密码与平台登录密码相互独立。'
}
