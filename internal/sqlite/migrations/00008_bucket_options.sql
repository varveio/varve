-- +goose Up

-- A Bucket's settings are its protocol's options, as text by the names the
-- protocol gives them, and apart from those what only its price depends on.
-- Before, they were one flat object whose region was an S3 Bucket's option
-- and any other Bucket's place for pricing.
--
-- A member another version wrote is kept, so that the Bucket is still known
-- to have one this version does not read.
--
-- Goose applies this migration in one transaction with its version row. It
-- leaves a row already in the new form as it is.
UPDATE bucket_bindings
SET
  settings = json_patch(
    CASE provider
      WHEN 's3' THEN json_remove(
        settings,
        '$.region',
        '$.endpoint_url',
        '$.use_path_style',
        '$.aws_profile'
      )
      WHEN 'gcs' THEN json_remove(
        settings,
        '$.region',
        '$.location_type',
        '$.dual_regions'
      )
      WHEN 'azblob' THEN json_remove(
        settings,
        '$.region',
        '$.account_kind',
        '$.redundancy'
      )
    END,
    json_object(
      'options', json(
        CASE
          WHEN provider = 's3' THEN json_object(
            'region', settings ->> '$.region',
            'endpoint_url', settings ->> '$.endpoint_url',
            'path_style', CASE settings ->> '$.use_path_style'
              WHEN 1 THEN 'true'
              WHEN 0 THEN 'false'
            END,
            'profile', settings ->> '$.aws_profile'
          )
        END
      ),
      'pricing', json(
        CASE
          WHEN provider = 'gcs' AND settings -> '$.region' IS NOT NULL THEN json_object(
            'location', settings ->> '$.region',
            'location_type', settings ->> '$.location_type',
            'data_locations', settings -> '$.dual_regions'
          )
          WHEN provider = 'azblob' AND settings -> '$.region' IS NOT NULL THEN json_object(
            'region', settings ->> '$.region',
            'account_kind', settings ->> '$.account_kind',
            'redundancy', settings ->> '$.redundancy'
          )
        END
      )
    )
  )
WHERE provider IN ('s3', 'gcs', 'azblob')
  AND settings -> '$.options' IS NULL
  AND settings -> '$.pricing' IS NULL;
