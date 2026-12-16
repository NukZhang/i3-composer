export type @@entity@@ = { id: string; @@ts@@ }
export type Draft = Partial<Omit<@@entity@@, 'id'>>
export type Page = {
  rows: { item: @@entity@@; scopeName: string }[]
  total: number
  sum: number | null
}
export const fields: {key: keyof Draft; label: string; type: string; bounds: number[] | null}[] =
  @@ui@@
