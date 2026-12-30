import { queryOptions } from "@tanstack/react-query";
import type { components } from "../v1.gen";
import { get, route } from "./request";

/** ReportFormat is one native provider report format that Varve can convert into an inventory. */
export type ReportFormat = components["schemas"]["ReportFormat"];

/** ReportFormatLocation describes the source location forms a report format accepts. */
export type ReportFormatLocation = components["schemas"]["ReportFormatLocation"];

/** ReportFormatOption is one format-specific option of a report format. */
export type ReportFormatOption = components["schemas"]["ReportFormatOption"];

/** ReportFormatTool describes the external command-line tool a report format may or must invoke. */
export type ReportFormatTool = components["schemas"]["ReportFormatTool"];

/** listReportFormats reads the provider report formats supported by this server. */
export async function listReportFormats(signal?: AbortSignal) {
  return (await get<components["schemas"]["ReportFormatList"]>(route`/report-formats`, undefined, signal)).items;
}

/** reportFormatsQuery lists the provider report formats supported by this server. */
export const reportFormatsQuery = queryOptions({
  queryKey: ["v1", "report-formats"] as const,
  queryFn: ({ signal }) => listReportFormats(signal),
  staleTime: Infinity,
});
