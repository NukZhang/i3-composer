import { request } from '../../../infrastructure/http/request'
import type { Page, @@entity@@, Draft } from '../types/@@module@@'

const path = '/api/@@slug@@'
export const login = (username:string, password:string) =>
  request('/api/i3-session/login', {username,password})
export const logout = () => request('/api/i3-session/logout', {})
export const detail = async (id:string):Promise<@@entity@@> =>
  (await request(path + '/' + encodeURIComponent(id))).json()
@@write@@
export const create = async (draft:Draft):Promise<@@entity@@> => (await request(path,draft)).json()
@@end@@
export async function search(params:Record<string,string>) {
  const response = await request(path + '?' + new URLSearchParams(params))
  return { writable: response.headers.get('X-Can-Create') === 'true',
           data: await response.json() as Page }
}
