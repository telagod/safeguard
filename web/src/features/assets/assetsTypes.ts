export interface AssetCompany {
  id: number;
  name: string;
}

export interface AssetCollection {
  id: number;
  name: string;
  source: string;
  asset_count: number;
}

export type PriorityMode = "high" | "p0" | "all";
export type SortByMode = "priority" | "recent";
export type ImportTab = "manual" | "fofa" | "shodan" | "scopesentry";
