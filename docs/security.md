# Security

Aerospike Backup Service (ABS) supports securely retrieving sensitive credentials—such as cluster passwords, storage credentials, and encryption keys—from a configured Secret Agent.

## Credential Handling

Credentials can be provided in one of the following ways:

* **Literal values** in the configuration file. This is **not recommended for production**.
* **File-based credentials**, such as `password-path` for cluster credentials.
* **Secret Agent references**, using values prefixed with `secrets:`. These values are resolved through the configured Secret Agent.

When a Secret Agent is configured, ABS resolves secret references through its secret resolver. Credentials are kept available only for the period required by backup and restore operations, so credential changes may not take effect immediately.

## Credential Rotation

The time at which a credential change takes effect depends on the type of credential:

* **Storage credentials:** Changes take effect when the service refreshes its storage connection, which can take up to <!-- tag StorageClientCacheTTL -->10 minutes<!-- /tag -->.
* **Cluster passwords:** Changes take effect when the existing connection is no longer in use and a new connection is established.
* **Encryption keys:** A new key is used when a new backup job starts.
* **HTTPS server certificate and key** (`service.https` `cert-file` and `key-file`): Rewrite the files at the **same paths**. The service polls both files every <!-- tag TLSReloadInterval -->10 seconds<!-- /tag --> and serves a successfully loaded pair on new TLS handshakes without restarting and without dropping in-flight connections. Changing the configured paths is a static-field change and requires a restart. An invalid replacement pair (parse failure or cert/key mismatch) is ignored: the last good certificate stays in service.
* **HTTPS client CA bundle** (`service.https` `client-ca-file`, when mTLS is enabled): Rewrite the file at the **same path** to rotate which client certificates are trusted. The service polls every <!-- tag TLSReloadInterval -->10 seconds<!-- /tag --> and applies the new pool to new handshakes without a restart. Append the new CA before removing the old one so clients can migrate gradually. An invalid replacement bundle is ignored and the last good pool stays in service.
* **HTTPS client CRL** (`service.https` `crl-file`, when mTLS is enabled): Rewrite the file at the **same path** to rotate client-certificate revocation. The service polls every <!-- tag TLSReloadInterval -->10 seconds<!-- /tag --> and applies a successfully parsed DER or PEM CRL bundle to new TLS connections without a restart. Changing the configured path requires a restart. An invalid replacement is ignored and the last complete CRL stays in service. When `crl-file` is set, every accepted client certificate must have a matching, authentic, current issuer CRL; an expired or future-dated CRL rejects clients. Only full CRLs are supported: a file that contains a delta CRL is invalid. TLS session resumption is disabled so a new CRL cannot be bypassed. Existing connections are not closed when the CRL changes.

OCSP and OCSP stapling are not supported. Use `crl-file` for client-certificate revocation.

## Secret Agent Availability

The Secret Agent must be available whenever ABS needs to retrieve a credential. If the Secret Agent is unavailable, new backup or restore operations that require a secret may fail.

Existing backup or restore jobs continue using the credentials that were resolved when the job started.

## Configuration

Secret Agent endpoints are configured under `secret-agents`. How an entity selects one depends on the entity:

* **Storage** ([S3](readme/dto/dto.s3storage.md), [Azure](readme/dto/dto.azurestorage.md), [GCP](readme/dto/dto.gcpstorage.md))
  and **HTTPS listener** ([`service.https`](readme/dto/dto.serverconfighttps.md)): `secret-agent-name` referencing an
  entry under `secret-agents`, or an inline `secret-agent` block. The two are mutually exclusive.
* **Cluster**: the same two keys, placed under [`credentials`](readme/dto/dto.credentials.md), not on the cluster itself.
* **Backup routine**: [`secret-agent`](readme/dto/dto.backuproutine.md) holding the name of an entry under
  `secret-agents`. The routine's agent resolves the encryption policy's `key-secret`.

```yaml
secret-agents:
  my-agent:
    address: localhost
    port: 5000
    connection-type: TCP

aerospike-clusters:
  my-cluster:
    seed-nodes:
      - host-name: localhost
        port: 3000
    credentials:
      user: backup
      password: secrets:abs:cluster-password
      secret-agent-name: my-agent

storage:
  my-s3:
    s3-storage:
      bucket: my-bucket
      s3-region: eu-central-1
      access-key-id: secrets:abs:s3-access-key-id
      secret-access-key: secrets:abs:s3-secret-access-key
      secret-agent-name: my-agent

backup-routines:
  my-routine:
    source-cluster: my-cluster
    storage: my-s3
    interval-cron: "0 0 0 * * ? *"
    namespaces: [ "test" ]
    secret-agent: my-agent
```

For configuration examples and details, see the [Configuration guide](configuration.md) 
and the [Aerospike Secret Agent documentation](https://aerospike.com/docs/tools/secret-agent).