export class HttpError extends Error {
  constructor(public status: number) {
    super(status === 403 ? '请核对登录凭据和访问权限' :
          status === 409 ? '记录已存在，请修改后重试' :
          status === 400 ? '请检查输入范围' : '请求失败，请稍后重试')
  }
}
export async function request(path: string, body?: unknown) {
  const res = await fetch(path, body === undefined ? {cache:'no-store'} : {
    method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)
  })
  if (!res.ok) throw new HttpError(res.status)
  return res
}

// 仅监测数据要求完整性证明，普通 CRUD 响应保留原始字段。
export function metricData(data: object) {
  return { dataComplete: 'dataComplete' in data && data.dataComplete === true }
}
