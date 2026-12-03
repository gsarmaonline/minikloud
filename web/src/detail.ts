import { create } from 'zustand'

// The resource detail drawer is shared by every page; this store holds which
// resource it shows.
interface DetailState {
  arn: string | null
  open: (arn: string) => void
  close: () => void
}

export const useDetail = create<DetailState>((set) => ({
  arn: null,
  open: (arn) => set({ arn }),
  close: () => set({ arn: null }),
}))
