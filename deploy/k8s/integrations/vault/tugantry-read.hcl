# Least-privilege HashiCorp Vault KV v2 policy for TuGantry runtime secrets.
# Bind this policy to the Kubernetes auth role mapped to `tugantry-backend`.
path "kv/data/tugantry/*" {
  capabilities = ["read"]
}

path "kv/metadata/tugantry/*" {
  capabilities = ["read", "list"]
}
