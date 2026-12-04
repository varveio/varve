import { useQuery } from "@tanstack/react-query";
import { type CloudAccount, cloudAccountListQuery } from "../api/v1/cloudAccounts";

const accountLabels: Record<CloudAccount["provider"], string> = { aws: "AWS account", gcp: "Google Cloud project", azure: "Azure subscription" };

/**
 * cloudAccountTitle says which provider account a Bucket belongs to, "AWS account 123456789012",
 * and the AWS profile the Bucket names of its own when it has one.
 */
export function cloudAccountTitle(account: Pick<CloudAccount, "provider" | "provider_account_id">, awsProfile: string | null) {
  const label = account.provider_account_id ? `${accountLabels[account.provider]} ${account.provider_account_id}` : accountLabels[account.provider];
  return awsProfile ? `${label}. This Bucket uses AWS profile ${awsProfile}.` : label;
}

/**
 * CloudAccountName is the name of the cloud account a Bucket belongs to (`listCloudAccounts`),
 * with its provider account behind a hover title. It shows nothing while the accounts load, or
 * if reading them fails, even with an earlier read cached.
 */
export function CloudAccountName({ awsProfile, cloudAccountID }: { awsProfile: string | null; cloudAccountID: string }) {
  const accounts = useQuery(cloudAccountListQuery);
  // Cached data outlives a failed refetch, which does not show it.
  const account = accounts.status === "success" ? accounts.data.find((item) => item.id === cloudAccountID) : undefined;
  if (!account) return null;

  return <span className="account-name secondary text-sm" title={cloudAccountTitle(account, awsProfile)}>{account.name}</span>;
}
