-- A record Varve v0.4.0-rc.2 wrote, dumped as SQL. See TestConvertedRecordOpens.
PRAGMA application_id = 1448236593;
BEGIN TRANSACTION;
CREATE TABLE bucket_bindings (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  namespace TEXT NOT NULL,
  bucket_name TEXT NOT NULL,
  cloud_account_pk INTEGER NULL REFERENCES cloud_accounts(cloud_account_pk),
  settings TEXT NOT NULL CHECK (json_valid(settings)),
  UNIQUE (provider, namespace, bucket_name)
) STRICT;
INSERT INTO "bucket_bindings" VALUES(2,'s3','http://127.0.0.1:5566','example-archive',NULL,'{"region":"us-east-1","endpoint_url":"http://127.0.0.1:5566","use_path_style":true}');
INSERT INTO "bucket_bindings" VALUES(3,'s3','aws','example-prod',1,'{"region":"eu-west-1","use_path_style":false}');
INSERT INTO "bucket_bindings" VALUES(4,'gcs','gcs','example-gcs',NULL,'{"region":"us-central1","location_type":"region"}');
CREATE TABLE cloud_accounts (
  cloud_account_pk INTEGER PRIMARY KEY,
  cloud_account_id BLOB NOT NULL UNIQUE CHECK (length(cloud_account_id) = 12),
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  provider TEXT NOT NULL,
  provider_account_id TEXT NULL,
  description TEXT,
  tags TEXT NOT NULL CHECK (json_valid(tags) AND json_type(tags) = 'object'),
  settings TEXT NOT NULL CHECK (json_valid(settings)),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (provider, provider_account_id)
) STRICT;
INSERT INTO "cloud_accounts" VALUES(1,X'6B34CFB6F384C39BA5FBF936','lab-aws','Lab AWS','aws','123456789012',NULL,'{}','{}','2026-12-30T09:32:38.065538593Z','2026-12-30T09:32:38.065538593Z');
CREATE TABLE goose_db_version (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		version_id INTEGER NOT NULL,
		is_applied INTEGER NOT NULL,
		tstamp TIMESTAMP DEFAULT (datetime('now'))
	);
INSERT INTO "goose_db_version" VALUES(1,0,1,'2026-12-30 09:32:37');
INSERT INTO "goose_db_version" VALUES(2,1,1,'2026-12-30 09:32:37');
INSERT INTO "goose_db_version" VALUES(3,2,1,'2026-12-30 09:32:37');
INSERT INTO "goose_db_version" VALUES(4,3,1,'2026-12-30 09:32:37');
INSERT INTO "goose_db_version" VALUES(5,4,1,'2026-12-30 09:32:37');
INSERT INTO "goose_db_version" VALUES(6,5,1,'2026-12-30 09:32:37');
INSERT INTO "goose_db_version" VALUES(7,6,1,'2026-12-30 09:32:37');
CREATE TABLE "inventories" (
  inventory_pk INTEGER PRIMARY KEY,
  id BLOB NOT NULL UNIQUE CHECK (length(id) = 12),
  storage_pk INTEGER NOT NULL REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  interruption_reason TEXT CHECK (
    interruption_reason IN ('stopped', 'folder_in_use', 'network', 'timeout', 'disk', 'configuration', 'process_lost', 'unknown')
  ),
  status TEXT NOT NULL CHECK (
    status IN (
      'pending',
      'running',
      'canceling',
      'interrupted',
      'failed',
      'canceled',
      'completed'
    )
  ),
  engine_phase TEXT CHECK (
    engine_phase IS NULL
    OR (engine_phase IN ('requested', 'starting') AND status = 'pending')
    OR (engine_phase = 'importing' AND status IN ('running', 'canceling'))
  ),
  engine_status TEXT GENERATED ALWAYS AS (coalesce(engine_phase, status)) VIRTUAL NOT NULL,
  scope_prefix TEXT,
  auth_mode TEXT CHECK (auth_mode IN ('anonymous', 'signed')),
  attempt INTEGER CHECK (attempt >= 1),
  requested_at TEXT,
  imported_at TEXT,
  ownership TEXT NOT NULL CHECK (ownership IN ('managed', 'external')),
  location TEXT,
  snapshot BLOB NOT NULL DEFAULT X'',
  storage_match TEXT CHECK (
    storage_match IS NULL
    OR (storage_match = 'name_only' AND ownership = 'external')
  ),
  attempt_started_at TEXT,
  settled_at TEXT,
  cancel_requested_at TEXT,
  launch_options TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(launch_options) AND json_type(launch_options) = 'array'),
  resupply TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(resupply) AND json_type(resupply) = 'array'),
  progress_phase TEXT CHECK (progress_phase IN ('listing', 'draining', 'publishing', 'finished')),
  progress_entries_listed INTEGER CHECK (progress_entries_listed >= 0),
  progress_entries_retained INTEGER CHECK (progress_entries_retained >= 0),
  progress_object_bytes_listed INTEGER CHECK (progress_object_bytes_listed >= 0),
  progress_allocated_bytes INTEGER CHECK (
    progress_allocated_bytes IS NULL
    OR (typeof(progress_allocated_bytes) = 'integer' AND progress_allocated_bytes >= 0)
  ),
  progress_as_of TEXT,
  listing_error TEXT CHECK (
    CASE
      WHEN listing_error IS NULL THEN 1
      WHEN json_valid(listing_error) THEN json_type(listing_error) = 'object'
      ELSE 0
    END
  ),
  coverage TEXT CHECK (coverage IN ('full', 'truncated')),
  object_count INTEGER CHECK (object_count >= 0),
  total_bytes INTEGER CHECK (total_bytes >= 0),
  allocated_bytes INTEGER CHECK (
    allocated_bytes IS NULL
    OR (typeof(allocated_bytes) = 'integer' AND allocated_bytes >= 0)
  ),
  unsized_files INTEGER NOT NULL DEFAULT 0 CHECK (unsized_files >= 0),
  unmeasured_entries INTEGER NOT NULL DEFAULT 0 CHECK (unmeasured_entries >= 0),
  observed_from TEXT,
  observed_through TEXT,
  unread_entries_only INTEGER CHECK (unread_entries_only IS NULL OR (unread_entries_only > 0 AND coverage IS 'truncated')),
  manifest_sha256 TEXT CHECK (manifest_sha256 IS NULL OR length(manifest_sha256) = 64),
  volume_id_kind TEXT NULL,
  volume_id_value TEXT NULL CHECK (
    (volume_id_kind IS NULL) = (volume_id_value IS NULL)
    AND (volume_id_kind IS NULL OR (ownership = 'managed' AND coverage IS NOT NULL))
  ),
  dataset_bytes INTEGER CHECK (dataset_bytes IS NULL OR dataset_bytes >= 0),
  artifact_state TEXT CHECK (artifact_state IN ('available', 'archived', 'deleted')),
  use_error TEXT,
  use_error_details TEXT CHECK (
    CASE
      WHEN use_error_details IS NULL THEN 1
      WHEN json_valid(use_error_details) THEN json_type(use_error_details) = 'object'
      ELSE 0
    END
  ),
  UNIQUE (storage_pk, id),
  CHECK (progress_phase IS NULL OR progress_as_of IS NOT NULL),
  CHECK ((progress_as_of IS NULL) = (progress_entries_listed IS NULL)),
  CHECK ((coverage IS NULL) = (observed_through IS NULL)),
  CHECK ((coverage IS NULL) = (manifest_sha256 IS NULL)),
  CHECK (
    coverage IS NOT NULL
    OR (
      unsized_files = 0
      AND unmeasured_entries = 0
    )
  ),
  CHECK (
    imported_at IS NOT NULL
    OR (
      requested_at IS NOT NULL
      AND attempt IS NOT NULL
      AND auth_mode IS NOT NULL
    )
  ),
  CHECK (
    ownership = 'managed'
    OR (
      imported_at IS NOT NULL
      AND location IS NOT NULL
      AND manifest_sha256 IS NOT NULL
    )
  ),
  CHECK (
    ownership = 'external'
    OR length(snapshot) = 0
  )
) STRICT;
INSERT INTO "inventories" VALUES(1,X'6B34CFB54C3F416F3B6FE99D',1,NULL,'completed',NULL,NULL,'signed',1,'2026-12-30T09:32:37.811409645Z',NULL,'managed',NULL,X'',NULL,'2026-12-30T09:32:37.818329500Z','2026-12-30T09:32:37.867499041Z',NULL,'[]','[]',NULL,NULL,NULL,NULL,NULL,NULL,NULL,'full',25,370738,434176,0,0,'2026-12-30T09:32:37.829064000Z','2026-12-30T09:32:37.839537000Z',NULL,'24f38e356797d900b7f831c78d5c6807664d31ca152b72309e3fcd78c047c815',NULL,NULL,NULL,'available',NULL,NULL);
INSERT INTO "inventories" VALUES(2,X'6B34CFB50B7F1E1E8FEA04E6',1,NULL,'completed',NULL,NULL,'signed',1,'2026-12-30T09:32:37.937240441Z',NULL,'managed',NULL,X'',NULL,'2026-12-30T09:32:37.946260687Z','2026-12-30T09:32:37.984839603Z',NULL,'[]','[]',NULL,NULL,NULL,NULL,NULL,NULL,NULL,'full',25,370738,434176,0,0,'2026-12-30T09:32:37.957606000Z','2026-12-30T09:32:37.962115000Z',NULL,'ab8cc2827b5ee89b5efd3ef542578a9c82960a76777c48ea865dc662f0fdd75d',NULL,NULL,NULL,'available',NULL,NULL);
INSERT INTO "inventories" VALUES(3,X'6B34CFB6417A2B34834DF376',2,NULL,'completed',NULL,NULL,'signed',1,'2026-12-30T09:32:38.156412411Z',NULL,'managed',NULL,X'',NULL,'2026-12-30T09:32:38.162024913Z','2026-12-30T09:32:38.239725733Z',NULL,'[]','[]',NULL,NULL,NULL,NULL,NULL,NULL,NULL,'full',62,18400,NULL,0,0,'2026-12-30T09:32:38.174392000Z','2026-12-30T09:32:38.208292000Z',NULL,'7a41cd67cdb443f407f9387f2fd16230e25ea862e8eb5428968ee72ab367d8af',NULL,NULL,NULL,'available',NULL,NULL);
CREATE TABLE inventory_handles (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  location TEXT NOT NULL CHECK (length(location) > 0),
  published_at TEXT NOT NULL,
  manifest_sha256 TEXT NOT NULL CHECK (length(manifest_sha256) = 64),
  attached_at TEXT NOT NULL,
  snapshot BLOB NOT NULL DEFAULT X'',
  refresh_from TEXT NOT NULL DEFAULT 'inventory' CHECK (refresh_from IN ('inventory', 'live')),
  filesystem_total_bytes INTEGER CHECK (filesystem_total_bytes > 0),
  filesystem_free_bytes INTEGER CHECK (filesystem_free_bytes >= 0),
  filesystem_available_bytes INTEGER CHECK (filesystem_available_bytes >= 0),
  filesystem_measured_at TEXT, figures_manifest_sha256 TEXT CHECK (
  figures_manifest_sha256 IS NULL
  OR length(figures_manifest_sha256) = 64
), figures_registration_generation INTEGER CHECK (
  (figures_registration_generation IS NULL) = (figures_manifest_sha256 IS NULL)
  AND (figures_registration_generation IS NULL OR figures_registration_generation >= 0)
), profiles_manifest_sha256 TEXT CHECK (
  profiles_manifest_sha256 IS NULL
  OR length(profiles_manifest_sha256) = 64
),
  CHECK (
    (filesystem_total_bytes IS NULL) = (filesystem_free_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_available_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_measured_at IS NULL)
  )
) STRICT;
INSERT INTO "inventory_handles" VALUES(1,'inventories/fs_dcqcvde9jcfftttq15fg/inv_dcqcvd8bfsf1t3va0jj0','2026-12-30T09:32:37.968245000Z','ab8cc2827b5ee89b5efd3ef542578a9c82960a76777c48ea865dc662f0fdd75d','2026-12-30T09:32:37.984839603Z',X'','live',67108864,66674688,66674688,'2026-12-30T09:32:37.962126000Z',NULL,NULL,NULL);
INSERT INTO "inventory_handles" VALUES(2,'inventories/bk_dcqcvdhs2silpjjfg6ng/inv_dcqcvdi1f8lj90qdudr0','2026-12-30T09:32:38.219088000Z','7a41cd67cdb443f407f9387f2fd16230e25ea862e8eb5428968ee72ab367d8af','2026-12-30T09:32:38.239725733Z',X'','inventory',NULL,NULL,NULL,NULL,'7a41cd67cdb443f407f9387f2fd16230e25ea862e8eb5428968ee72ab367d8af',3,'7a41cd67cdb443f407f9387f2fd16230e25ea862e8eb5428968ee72ab367d8af');
CREATE TABLE machines (
  machine_pk INTEGER PRIMARY KEY,
  machine_id BLOB NOT NULL UNIQUE CHECK (typeof(machine_id) = 'blob' AND length(machine_id) = 12),
  name TEXT NOT NULL UNIQUE,
  description TEXT CHECK (length(description) > 0),
  tags TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(tags) AND json_type(tags) = 'object'),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;
INSERT INTO "machines" VALUES(1,X'6B34CFB539965B4138A2D1D4','sandbox',NULL,'{}','2026-12-30T09:32:37.610114173Z','2026-12-30T09:32:37.610114173Z');
CREATE TABLE path_attributes (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  key TEXT NOT NULL CHECK (length(key) > 0),
  value_json TEXT NOT NULL CHECK (
    json_valid(value_json)
    AND json_type(value_json) IN ('text', 'integer', 'real', 'true', 'false')
  ),
  PRIMARY KEY (storage_pk, path, key),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;
INSERT INTO "path_attributes" VALUES(1,'lab/runs/42','lr','0.00025');
INSERT INTO "path_attributes" VALUES(1,'lab/runs/42','model','"v1"');
INSERT INTO "path_attributes" VALUES(1,'lab/runs/42','seed','7');
INSERT INTO "path_attributes" VALUES(1,'lab/runs/42','done','true');
CREATE TABLE path_own_classes (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  storage_class TEXT NOT NULL,
  object_count INTEGER NOT NULL CHECK (object_count > 0),
  size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
  unsized_objects INTEGER NOT NULL CHECK (unsized_objects >= 0 AND unsized_objects <= object_count),
  billable_bytes INTEGER NOT NULL CHECK (billable_bytes >= size_bytes),
  objects_at_minimum INTEGER NOT NULL CHECK (objects_at_minimum >= 0 AND objects_at_minimum <= object_count - unsized_objects),
  minimum_bytes INTEGER NOT NULL CHECK (minimum_bytes >= 0),
  PRIMARY KEY (storage_pk, path, storage_class),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;
INSERT INTO "path_own_classes" VALUES(2,'','STANDARD',2,10,0,10,0,0);
INSERT INTO "path_own_classes" VALUES(2,'runs/','STANDARD',40,12400,0,12400,0,0);
INSERT INTO "path_own_classes" VALUES(2,'runs/','STANDARD_IA',10,3100,0,1310720,10,131072);
INSERT INTO "path_own_classes" VALUES(2,'runs/00/','STANDARD_IA',10,2890,0,1310720,10,131072);
CREATE TABLE path_pattern_rules (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  rules_format INTEGER NOT NULL CHECK (rules_format >= 1),
  rules BLOB NOT NULL CHECK (
    length(rules) >= 2
    AND substr(rules, 1, 1) IN (X'00', X'01')
  ),
  PRIMARY KEY (storage_pk, path),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;
CREATE TABLE path_profiles (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  inventory_id BLOB NOT NULL CHECK (length(inventory_id) = 12),
  profile_version INTEGER NOT NULL CHECK (profile_version >= 1),
  producer TEXT NOT NULL CHECK (length(producer) > 0),
  profile BLOB NOT NULL CHECK (
    length(profile) >= 2
    AND substr(profile, 1, 1) IN (X'00', X'01')
  ), patterns BLOB CHECK (
  patterns IS NULL
  OR length(patterns) >= 2
  AND substr(patterns, 1, 1) IN (X'00', X'01')
),
  PRIMARY KEY (storage_pk, path),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;
INSERT INTO "path_profiles" VALUES(2,'',X'6B34CFB6417A2B34834DF376',3,'varve',X'0128B52FFD64C707051200B21C582F5009DB00F07FACFFFF8F94166F8894496DC9FD41DA92E716214336FA0143197C29AB92A8A989525C71608D799E6305D3C4EDB663BDB31D7C5DA7F4487B375EED06F4B99A58BB8510017A8F9A98F93E0FD24C003BA5FAF68EDE9C5DA18C0E96E0A52CB62C8B31CC7110CC14049C5A0B5B168E3B697435B5950F6A87FD78BCE74A69BFCF8CD746783531D7765C7AB5805C476916735B6250DFE341EF23ED76D268675F485F2DBA4A5782A6033A19A6D4AC841D2761859524611B1E3C2492C6BB5A08E885499681C34A628103B31E85595AA026E601077EBB6CC6930FA2BD9A1613475214678CDC7DCEB5643C2923433D018122E1804221C1DB5D375EA5D73EA2A0DDB6B54F3E88759FAE115E71BBADCD505FE46A4349A1ABE90B6B3504BBCFC18E50843472D73E79C50EF68368A774C5BC34ABDDF66D605C31A6DDB68CD023EDF25D7AAFBEC01CD63003D0288D29CD61055612B61286317B7B3FB36B435D1F095620404200A7907A843800E690135071126CD8800255141A9B01AD339A350ABC81625DCA71A7EF62B88F4C25CB17275B091951684101EE8BC19660944D89B69544DE6DF0150B7883829DDF6607D9D7772F1833D0AD07564953D4B86A3BE2654D1B000C28E2824680FCE70F857DC58833BE1A1A4DC2ED1926D23630A387D2EF1B7C338E74309552B22B08039B49086933E0596A0E25EDAC81B4237D3CC60C44C718175F01DB43226B50E3F41CA022076B230035FEE01E94EBBBFDE27C0A13F813A06CBEBD08B5B7836CC070D177BE382EBDBA9ACDAE41A29DD6226E89022EF0496C',X'0128B52FFD642B076D150032666E2F5067DB00FF4897010000048A6E6C44E45F5444849EB4A5A7257B3D6A5A980F42E31CD93844DD4489487D5D26005015934E0CA53917723172B65983F6BD766D268551160B458004A314148964592C4BF3362673D7666ADEC916461809CFD8B2CD8717BA36FD6884752D02B00E0D22184C601011B147A7E50B0508085860F83AC42A78C451A0C62DC56B33354AC228A594528AB1CE8FBD368B45A94429128A524A2D3AE94AB3D7D7C9D64E7AD72FEAEB0FF620C3020203090E0CF8FA4A88BE3A27C1F57D0C5E55378EF23AA9066CCCED5DBFBD4EBEF87C9DA566CDCE36209B57661D32C9CEDCC6366CD7469150129D54B2CE8E66F27AA5BEBE92630E32F69551D61D0DB50707DA073FADB9356B86DCB668A7C46C9F94E26C5CDF2B2D984C224C4AE4A02793095312496028CDAF6F3327DFF6238C757E881336D6DCF0C0D6BC4828248A81D6F1347B4BD2CFCE065D27B5CEEB5AE4400B690CA5AB520A85649DB7211A9C853476D6B5E89175C73AF6756A18EB0C23B39DCEB263D13AB452B2E7FA86527C763A0E141DBDEFAA30EB0B69EC44D6F7813B3782ED7A2639800B89333A58271FE3AFC3D878AE83F31CDD666C38764DD69BBD19A34702632070C221ABE301887FE0CC0AA5174C1D2CE902E32FF09F9501A615481788E920C938F8EBD898886395E03B0401CC50323080C136F68D830CAEF0EB86E91FC1AEE16E224391AC81851BEA1B6C6CC69D4662A00DD44981CB17AA10557AB2F1775024ABEB2840BB5040144060BB1B97E9A72142069FD6A745CD9318F7EC90387669351C9D2983DD03A83C93E5E4B13D93630CA5C2FB90E0C5815B3F828BE3B244B30E8115174722186B8FF52402FA9C34B6533B7A81076B912D078BD1313CFB0589E754FDD1011FF4371F539C11B0DD52A4CEF41F900024E36FC4FCBF13941987A07A7457DA2623B9B87F881DCB02233366F969414D');
INSERT INTO "path_profiles" VALUES(2,'runs/',X'6B34CFB6417A2B34834DF376',3,'varve',X'0128B52FFD64E10ACD1200D29C5525206D2C00504DB564178DFF2422BF49B27640A585965056900E24BA3B1F5717170900090007D7C5F0B665BDB49F2876A5D52DF88EC4DA1114747631F0B67130D3B8F6D8356EAFF16BB4855D4EBB509CE8C5BD16C0E0C3F71429ED1A4D2981CE9CCB35B8BDE696A539C6350CF72878A66A92544ECF8DCFD31312E794105EDC4290F02040782C281CFEE948ACD4B5B7249752D3D9D57646093EEAC92442670DFE42545E2BA3B3ABB6E45267CEED0AA2C6C984BAB7E02DA5A4A57D27FACCE95ADD4AA212147DA095A329DC340A3F7E4AC352C468D15022F1CC11E885510E164D91060BA6418FB9726017FBC0820F3F1B12E7AD0A69CF2EA701DEB6B5714217EA2AA33386B7B51F6A9C9EDAD1A4A4B3EB0CAD4186BBF1895A4A32A2A6E7DA38CFF889BA425A5A9D71F31C0DDEF6A5809C31036F7B4AE916FC8C97BA6767708D73B003703CE81E6C78819FE29AC23876876F88766DA9EBAD692080228033B70E62A601E0849E40A02022084B0341600AAF193CB60C8B0B10F81408FBF881C0D4503970622D80337C54830B14B6E61B70A6CDFEF6B221F8CDB7EBEA11015207C8E8D85A88CDF0B9069728D4CA2E10F6B93C5B34844C10F80CA0E06B1763A0C74C9DC92F3E5309FCB37D2DB321EB70C1514F34FE6AC108E021856EC6D0E689035B8708F708FC0944AF79F589601EA03B8963943F6A6E21D69F1BD21B0C880B784C2E2833E4D7534B0ED03304820D151C4CAD944C158487CD1C425A19F02C3577493BD540DA913E3CC63CA2E38C8B5E01EB19B8044A18D438BD07A8E4E03D0270E30F6D7C6202E1A1FA7F419CDFEADC61761A2F9A192CE29A28EF01B4D8',X'0128B52FFD641907A51200F2E26123304D9D0020B7AC65342DB235776203D44256B46BDD63884C86A00879F8585D1818940A55C310A82E0C721C89228826C9C0A128AB5290E468DED936CE859E8C9CEDE6A085D07D3515B2200CA30C248B1228AB4A0E05A390D886538BE665CCF6BE9AAA418E45555555BF60E788FD6A1885EAA14A82A8AA2A56B5769ACDBE4F72FD26F875859E3DA2C19860A070B0805070F69524FAEBBD29B22F6CF14BDBB194BE2A6544C7ECE0D7B7F749503E67E7A95BB3B38CD8E6D7C21E9BC4CE5CC676745F8D9220C7AAF460E74637E9EBAA67DFE9B50749F6D782B0371A72100EB411FCB866D7AD197AEBA29D13B785D22427E3EBBD93C36C52408550003D9B24501DD4D9B7DB93E0F6A9053B43C8195D6B6678A26B86B6F17483FDEC74D057A5ECBCCF450EB4138EE3F4A54C4270B0F3B60483B3138E9D7D2E3AC5FE5ACBFEAA9A053B47C96DA7B3FC5AC40EAD24B5E7EB1D27F9EC741C48367AE1972EEC3BE1D8A1D8F7893B378AEEEBCB01107742CE08609F041B9F3D4AC7731F1CD8683725E3B5AF83BD1B9C323A155920D0C221A2EA3E84C990457C862E99C11B9B423E380B53CA378E64324B01168C79921EE82E8DAC41F66CDB6210480314E0C0AFBB19C35125BC630C304341415343E40106CDAA00806E19224917180AEFB8CDB946DFA4316CE4D26A71746619EC07E0F24C9693C7F42CC78482E13D91E0E503B77C04978FCB92663904165E9C8960EC7BAC4722A0CE35633B65E30B1CCC222F078BD133ECD20BFEC66999A3EF3EE85B760C5C42C0B64A91FA4CFB6F860F887929205407381CCBAB6BD3320ED91D3D87D85516181934034F8F0496');
INSERT INTO "path_profiles" VALUES(2,'runs/00/',X'6B34CFB6417A2B34834DF376',3,'varve',X'0128B52FFD645A04BD0D0032994B25108D5600140FB52407A56746F48B89843E81F34109F28B6043E095BCF144E0200200000A04D3C4EDB663BDB31D7C5D6774A9BD27AF760475AE266EB7B32B9491E25C51EEA4D0D5D456BEA71D76A5F29CABD57E9D19AF8DF06AAA4DB9F42A723B82A8AF52A1F752BB9D34DAD977A2AF225DA31B3D5382CE871939D6C24DB330C3CCD2B0140F2E1ACBE45D45063A80B1AC83C55AA2C182B11C8639725013132CF8EDB2254F56447B3545262882E28C90BBCF316BF062966B2979524689FAA3C041121E1084C782C2DB5D4F5EA5D75E6A68B76DED93CE75BA4678C5EDB6F6437D90AB0D257DAEA633ACD504D87D0E767C22A490BBF6C92B76B02BA29DD115370ED66EFB5248AE78B5DB96F1B9D42EDFA5F7EA0CAC610E66000EA631A635BCC0CCC2D6C260CCDEDECEECDA4FD74B013000A7E400C0A103C6288C97BF42C1C15CF0205D50652A3F6791A0A80D5C8AC1FF8B42109B61B40EA6542999550036B0990A016D32E0A952735A92CED4206A47F4EC316583E8A88C0A73054C1F0AC381A936401527A706A0CA41E0EA002AE38FEE99DA0D1CB6BDC7641C950C18072E087B03B3897F76903466B911D8AED17C4F3C43355C15059AB39BBD',X'0128B52FFD646B03850E00629E5523406B9C00401CC65A46786579408230B562880871B43AC6248B45134D5EB23B1DC3F0BA1553258B22A10824124562A1AC6A11A0280B63EC61174E319A379AFABE988A491005A39D1DFBC5545F3BCD6EDF275DBF49591C2AC103028482048381B7AF7CE8AFF726D8BE92C22FD68EA3FCAA1625828ED9495FDFDE27A5E840F7769E5A9B9B8DA0CEAF6569872AB9991B6D43F7C528C9224114AB42DAB9D12ABFCE1863ECED3B3D6D90B1BFD8D2DEE8C73934CF3AD871CDAEB5F979EBA09D13EB4A728A33FA7AEFC4305502540885E8A9F2EDDBFAA4B47D8AD1CE0E7142A7CD0A0E74CDEE79B6E1B44AEDEC74CF57C5DA799F839A671F8EE1F4C50416493B6F3F2834FB70DCEC73D0A9F6A71DFBAB6218ED0C23EBCE66F929D4FEAC94EA7CBDE1149D9D4DF3C446AFF4C590F67D386EA8F675E0CE85A0FBBA0241C07DC40921F64949F9ED303A9EDBD0488D7633464FBF90F6566946E8542E0000C4C01B505F906000E2A8102D293C74C1E81D82147382245020488C536C9C2C84E882703AE4A2B89A69008EB502DB6286CBBF8982702E9B6808838817020E81CD40D8802DFC9143F502D4D9A15F1BDD8E413B62C7B07245795B81549B6D0F719A5988535E1036ADC621F38EAE86D855596064CA0C15D64FCA');
CREATE TABLE path_tags (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  PRIMARY KEY (storage_pk, path, key),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE,
  CHECK (length(key) > 0 AND length(value) > 0)
) STRICT;
INSERT INTO "path_tags" VALUES(1,'lab/runs/42','owner','dana');
CREATE TABLE paths (
  registration_pk INTEGER PRIMARY KEY AUTOINCREMENT,
  storage_pk INTEGER NOT NULL REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  path TEXT NOT NULL COLLATE BINARY,
  description TEXT NULL CHECK (description IS NULL OR length(description) > 0),
  updated_at TEXT NOT NULL,
  refresh_generation INTEGER NOT NULL DEFAULT 0 CHECK (refresh_generation >= 0),
  kind TEXT NULL CHECK (
    kind IN (
      'absent',
      'file',
      'directory',
      'symlink',
      'other',
      'object',
      'prefix',
      'object_and_prefix'
    )
  ),
  coverage TEXT NULL CHECK (coverage IN ('full', 'truncated')),
  entry_allocated_bytes INTEGER NULL CHECK (entry_allocated_bytes >= 0),
  entry_size_bytes INTEGER NULL CHECK (entry_size_bytes >= 0),
  entry_last_modified_at TEXT NULL,
  subtree_file_count INTEGER NULL CHECK (subtree_file_count >= 0),
  subtree_allocated_bytes INTEGER NULL CHECK (subtree_allocated_bytes >= 0),
  subtree_size_bytes INTEGER NULL CHECK (subtree_size_bytes >= 0),
  subtree_last_modified_at TEXT NULL,
  subtree_unsized_files INTEGER NOT NULL DEFAULT 0 CHECK (subtree_unsized_files >= 0),
  subtree_unmeasured_entries INTEGER NOT NULL DEFAULT 0 CHECK (subtree_unmeasured_entries >= 0),
  observed_at TEXT NULL,
  permission_denied_count INTEGER NULL CHECK (permission_denied_count >= 0),
  nested_mount_count INTEGER NULL CHECK (nested_mount_count >= 0),
  symlink_count INTEGER NULL CHECK (symlink_count >= 0),
  over_budget_count INTEGER NULL CHECK (over_budget_count >= 0),
  io_error_count INTEGER NULL CHECK (io_error_count >= 0),
  unread_entries_only INTEGER CHECK (unread_entries_only IS NULL OR (unread_entries_only > 0 AND coverage IS 'truncated')),
  registered_at TEXT NOT NULL,
  varve_home INTEGER NOT NULL DEFAULT 0 CHECK (varve_home IN (0, 1)),
  observation_inventory_id BLOB CHECK (
    observation_inventory_id IS NULL
    OR (length(observation_inventory_id) = 12 AND observation_source IS 'inventory')
  ),
  observation_source TEXT NULL CHECK (
    observation_source IS NULL
    OR observation_source IN ('live', 'inventory')
    AND observed_at IS NOT NULL
  ),
  observation_run TEXT NULL CHECK (
    observation_run IS NULL
    AND (
      observation_source IS NULL
      OR observation_source = 'live'
    )
    OR observation_run IS NOT NULL
    AND coalesce(observation_source, '') = 'inventory'
    AND length(observation_run) = 64
  ),
  version_inventory_id BLOB NULL CHECK (
    version_inventory_id IS NULL
    OR length(version_inventory_id) = 12
  ),
  version_manifest_sha256 TEXT NULL CHECK (
    version_manifest_sha256 IS NULL
    OR length(version_manifest_sha256) = 64
  ), own_file_count INTEGER CHECK (own_file_count >= 0), own_size_bytes INTEGER CHECK (own_size_bytes >= 0), own_unsized_files INTEGER CHECK (own_unsized_files >= 0), own_last_modified_at TEXT, own_newest_files INTEGER CHECK (own_newest_files >= 0), own_coverage TEXT CHECK (
  own_coverage IS NULL
  AND own_file_count IS NULL
  AND own_size_bytes IS NULL
  AND own_unsized_files IS NULL
  AND own_last_modified_at IS NULL
  AND own_newest_files IS NULL
  OR own_coverage IS NOT NULL
  AND own_coverage IN ('full', 'truncated')
  AND own_file_count IS NOT NULL
  AND own_size_bytes IS NOT NULL
  AND own_unsized_files IS NOT NULL
  AND own_unsized_files <= own_file_count
  AND own_newest_files IS NOT NULL
  AND own_newest_files <= own_file_count
  AND (own_newest_files > 0) = (own_last_modified_at IS NOT NULL)
), registration_method TEXT NOT NULL DEFAULT 'manual' CHECK (
  registration_method IN ('manual', 'object_count', 'parent')
),
  UNIQUE (storage_pk, path),
  CHECK ((version_inventory_id IS NULL) = (version_manifest_sha256 IS NULL)),
  CHECK (version_inventory_id IS NULL OR observed_at IS NOT NULL),
  CHECK (version_inventory_id IS NULL OR observation_source = 'live'),
  CHECK (
    (
      kind IS NULL
      AND coverage IS NULL
      AND entry_size_bytes IS NULL
      AND entry_allocated_bytes IS NULL
      AND entry_last_modified_at IS NULL
      AND subtree_file_count IS NULL
      AND subtree_size_bytes IS NULL
      AND subtree_allocated_bytes IS NULL
      AND subtree_last_modified_at IS NULL
      AND observed_at IS NULL
      AND permission_denied_count IS NULL
      AND nested_mount_count IS NULL
      AND symlink_count IS NULL
      AND over_budget_count IS NULL
      AND io_error_count IS NULL
    )
    OR (
      kind IS NOT NULL
      AND observation_source IS NOT NULL
      AND coverage IS NOT NULL
      AND observed_at IS NOT NULL
      AND permission_denied_count IS NOT NULL
      AND nested_mount_count IS NOT NULL
      AND symlink_count IS NOT NULL
      AND over_budget_count IS NOT NULL
      AND io_error_count IS NOT NULL
    )
  ),
  CHECK (kind IN ('file', 'object', 'object_and_prefix') OR entry_size_bytes IS NULL),
  CHECK (kind = 'file' OR entry_allocated_bytes IS NULL),
  CHECK (kind = 'directory' OR subtree_allocated_bytes IS NULL),
  CHECK (kind <> 'file' OR observation_source = 'inventory' OR entry_size_bytes IS NOT NULL),
  CHECK (kind <> 'directory' OR observation_source = 'inventory' OR subtree_size_bytes IS NOT NULL),
  CHECK (coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL OR entry_last_modified_at IS NULL),
  CHECK (kind IN ('directory', 'prefix', 'object_and_prefix') OR subtree_file_count IS NULL),
  CHECK (
    (subtree_file_count IS NULL AND subtree_size_bytes IS NULL AND subtree_allocated_bytes IS NULL AND subtree_last_modified_at IS NULL)
    OR (
      subtree_file_count IS NOT NULL
      AND (kind = 'directory' OR coalesce(subtree_size_bytes, subtree_allocated_bytes) IS NOT NULL OR subtree_unsized_files > 0)
    )
  ),
  CHECK (
    subtree_file_count IS NOT NULL
    OR (
      subtree_unsized_files = 0
      AND subtree_unmeasured_entries = 0
    )
  ),
  CHECK (kind <> 'absent' OR coverage = 'full'),
  CHECK (kind <> 'absent' OR (entry_size_bytes IS NULL AND subtree_file_count IS NULL)),
  CHECK (kind NOT IN ('file', 'object') OR coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL),
  CHECK (kind NOT IN ('directory', 'prefix') OR subtree_file_count IS NOT NULL),
  CHECK (kind <> 'object_and_prefix' OR (coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL AND subtree_file_count IS NOT NULL))
) STRICT;
INSERT INTO "paths" VALUES(1,1,'',NULL,'2026-12-30T09:32:37.610114173Z',2,'directory','full',NULL,NULL,NULL,25,434176,370738,'2026-12-30T09:32:37.549643000Z',0,0,'2026-12-30T09:32:37.962115000Z',0,0,7,0,0,NULL,'2026-12-30T09:32:37.610114173Z',0,X'6B34CFB50B7F1E1E8FEA04E6','inventory','ab8cc2827b5ee89b5efd3ef542578a9c82960a76777c48ea865dc662f0fdd75d',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'manual');
INSERT INTO "paths" VALUES(2,1,'lab',NULL,'2026-12-30T09:32:37.610114173Z',2,'directory','full',NULL,NULL,NULL,1,40960,40960,'2026-12-30T09:32:37.549643000Z',0,0,'2026-12-30T09:32:37.962115000Z',0,0,1,0,0,NULL,'2026-12-30T09:32:37.610114173Z',0,X'6B34CFB50B7F1E1E8FEA04E6','inventory','ab8cc2827b5ee89b5efd3ef542578a9c82960a76777c48ea865dc662f0fdd75d',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'manual');
INSERT INTO "paths" VALUES(3,1,'lab/runs/42','Baseline, reranker off','2026-12-30T09:32:37.681037715Z',2,'directory','full',NULL,NULL,NULL,1,40960,40960,'2026-12-30T09:32:37.549643000Z',0,0,'2026-12-30T09:32:37.962115000Z',0,0,0,0,0,NULL,'2026-12-30T09:32:37.636758767Z',0,X'6B34CFB50B7F1E1E8FEA04E6','inventory','ab8cc2827b5ee89b5efd3ef542578a9c82960a76777c48ea865dc662f0fdd75d',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'manual');
INSERT INTO "paths" VALUES(6,1,'lab/gone',NULL,'2026-12-30T09:32:37.700910110Z',3,'absent','full',NULL,NULL,NULL,NULL,NULL,NULL,NULL,0,0,'2026-12-30T09:32:37.962115000Z',0,0,0,0,0,NULL,'2026-12-30T09:32:37.700910110Z',0,X'6B34CFB50B7F1E1E8FEA04E6','inventory','ab8cc2827b5ee89b5efd3ef542578a9c82960a76777c48ea865dc662f0fdd75d',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'manual');
INSERT INTO "paths" VALUES(7,1,'lab/runs',NULL,'2026-12-30T09:32:37.748523519Z',2,'directory','full',NULL,NULL,NULL,1,40960,40960,'2026-12-30T09:32:37.549643000Z',0,0,'2026-12-30T09:32:37.962115000Z',0,0,1,0,0,NULL,'2026-12-30T09:32:37.748523519Z',0,X'6B34CFB50B7F1E1E8FEA04E6','inventory','ab8cc2827b5ee89b5efd3ef542578a9c82960a76777c48ea865dc662f0fdd75d',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'manual');
INSERT INTO "paths" VALUES(9,2,'',NULL,'2026-12-30T09:32:38.087645566Z',2,'prefix','full',NULL,NULL,NULL,62,NULL,18400,'2026-12-30T09:25:11.000000000Z',0,0,'2026-12-30T09:32:38.208292000Z',0,0,0,0,0,NULL,'2026-12-30T09:32:38.087645566Z',0,X'6B34CFB6417A2B34834DF376','inventory','7a41cd67cdb443f407f9387f2fd16230e25ea862e8eb5428968ee72ab367d8af',NULL,NULL,2,10,0,'2026-12-30T09:25:11.000000000Z',2,'full','manual');
INSERT INTO "paths" VALUES(10,2,'runs/00/',NULL,'2026-12-30T09:32:38.119041293Z',2,'prefix','full',NULL,NULL,NULL,10,NULL,2890,'2026-12-30T09:25:11.000000000Z',0,0,'2026-12-30T09:32:38.208292000Z',0,0,0,0,0,NULL,'2026-12-30T09:32:38.119041293Z',0,X'6B34CFB6417A2B34834DF376','inventory','7a41cd67cdb443f407f9387f2fd16230e25ea862e8eb5428968ee72ab367d8af',NULL,NULL,10,2890,0,'2026-12-30T09:25:11.000000000Z',10,'full','manual');
INSERT INTO "paths" VALUES(11,2,'runs/',NULL,'2026-12-30T09:32:38.298373426Z',1,'prefix','full',NULL,NULL,NULL,60,NULL,18390,'2026-12-30T09:25:11.000000000Z',0,0,'2026-12-30T09:32:38.208292000Z',0,0,0,0,0,NULL,'2026-12-30T09:32:38.298373426Z',0,X'6B34CFB6417A2B34834DF376','inventory','7a41cd67cdb443f407f9387f2fd16230e25ea862e8eb5428968ee72ab367d8af',NULL,NULL,50,15500,0,'2026-12-30T09:25:11.000000000Z',50,'full','parent');
INSERT INTO "paths" VALUES(12,3,'',NULL,'2026-12-30T09:32:38.330519355Z',0,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,0,0,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'2026-12-30T09:32:38.330519355Z',0,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'manual');
INSERT INTO "paths" VALUES(13,4,'',NULL,'2026-12-30T09:32:38.359082473Z',0,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,0,0,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'2026-12-30T09:32:38.359082473Z',0,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,'manual');
CREATE TABLE record_machine (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  machine_pk INTEGER NOT NULL REFERENCES machines(machine_pk) ON DELETE RESTRICT
) STRICT;
INSERT INTO "record_machine" VALUES(1,1);
CREATE TABLE storage_resources (
  storage_pk INTEGER PRIMARY KEY,
  inventory_id BLOB,
  storage_id BLOB NOT NULL CHECK (typeof(storage_id) = 'blob' AND length(storage_id) = 12),
  slug TEXT NULL,
  resource_kind TEXT NOT NULL CHECK (resource_kind IN ('filesystem', 'bucket')),
  declared_locator TEXT NULL,
  current_locator TEXT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  machine_pk INTEGER REFERENCES machines(machine_pk) ON DELETE RESTRICT,
  live_listing INTEGER NOT NULL DEFAULT 1 CHECK (live_listing IN (0, 1)),
  marker_expected INTEGER NOT NULL DEFAULT 0 CHECK (marker_expected IN (0, 1)),
  boot_volume_group TEXT NULL,
  volume_id_kind TEXT NULL,
  volume_id_value TEXT NULL CHECK (
    (volume_id_kind IS NULL) = (volume_id_value IS NULL)
    AND (volume_id_kind IS NULL OR resource_kind = 'filesystem')
  ),
  inventory_retention TEXT NOT NULL DEFAULT 'two' CHECK (inventory_retention IN ('latest', 'two', 'all')), registration_generation INTEGER NOT NULL DEFAULT 0 CHECK (registration_generation >= 0),
  FOREIGN KEY (storage_pk, inventory_id) REFERENCES inventories(storage_pk, id) ON DELETE NO ACTION,
  UNIQUE (storage_id),
  CHECK (slug IS NOT NULL OR resource_kind = 'filesystem'),
  CHECK ((machine_pk IS NOT NULL) = (resource_kind = 'filesystem')),
  CHECK (resource_kind = 'filesystem' OR marker_expected = 0),
  CHECK (
    boot_volume_group IS NULL
    OR (resource_kind = 'filesystem' AND json_valid(boot_volume_group))
  ),
  CHECK (
    (resource_kind = 'filesystem' AND declared_locator IS NOT NULL AND current_locator IS NOT NULL)
    OR (resource_kind = 'bucket' AND declared_locator IS NULL AND current_locator IS NULL)
  )
) STRICT;
INSERT INTO "storage_resources" VALUES(1,X'6B34CFB50B7F1E1E8FEA04E6',X'6B34CFB5C99B1EFEF7BA095F','work','filesystem','file:///srv/work','file:///srv/work','2026-12-30T09:32:37.610114173Z','2026-12-30T09:32:37.610114173Z',1,1,0,NULL,NULL,NULL,'two',7);
INSERT INTO "storage_resources" VALUES(2,X'6B34CFB6417A2B34834DF376',X'6B34CFB63C17255CCE6F81AF','archive','bucket',NULL,NULL,'2026-12-30T09:32:38.087645566Z','2026-12-30T09:32:38.087645566Z',NULL,1,0,NULL,NULL,NULL,'two',3);
INSERT INTO "storage_resources" VALUES(3,NULL,X'6B34CFB6CA2D72449C014728','prod','bucket',NULL,NULL,'2026-12-30T09:32:38.330519355Z','2026-12-30T09:32:38.330519355Z',NULL,1,0,NULL,NULL,NULL,'two',1);
INSERT INTO "storage_resources" VALUES(4,NULL,X'6B34CFB6B0DB94CAAD5FE4FE','gdata','bucket',NULL,NULL,'2026-12-30T09:32:38.359082473Z','2026-12-30T09:32:38.359082473Z',NULL,1,0,NULL,NULL,NULL,'two',1);
CREATE UNIQUE INDEX storage_resources_slug_idx
ON storage_resources(slug);
CREATE UNIQUE INDEX storage_resources_current_locator_idx
ON storage_resources(machine_pk, current_locator)
WHERE current_locator IS NOT NULL;
CREATE UNIQUE INDEX storage_resources_boot_volume_group_idx
ON storage_resources(machine_pk)
WHERE boot_volume_group IS NOT NULL;
CREATE TRIGGER machines_name_insert
BEFORE INSERT ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE slug = NEW.name)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;
CREATE TRIGGER machines_name_update
BEFORE UPDATE OF name ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE slug = NEW.name)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;
CREATE TRIGGER storage_resources_slug_insert
BEFORE INSERT ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE name = NEW.slug)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;
CREATE TRIGGER storage_resources_slug_update
BEFORE UPDATE OF slug ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE name = NEW.slug)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;
CREATE TRIGGER machines_id_insert
BEFORE INSERT ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE storage_id = NEW.machine_id)
BEGIN
  SELECT RAISE(ABORT, 'machine ID already in use by a storage');
END;
CREATE TRIGGER machines_id_update
BEFORE UPDATE OF machine_id ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE storage_id = NEW.machine_id)
BEGIN
  SELECT RAISE(ABORT, 'machine ID already in use by a storage');
END;
CREATE TRIGGER storage_resources_id_insert
BEFORE INSERT ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE machine_id = NEW.storage_id)
BEGIN
  SELECT RAISE(ABORT, 'storage ID already in use by a machine');
END;
CREATE TRIGGER storage_resources_id_update
BEFORE UPDATE OF storage_id ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE machine_id = NEW.storage_id)
BEGIN
  SELECT RAISE(ABORT, 'storage ID already in use by a machine');
END;
CREATE INDEX bucket_bindings_cloud_account_idx
ON bucket_bindings(cloud_account_pk);
CREATE INDEX path_tags_key_storage_path_idx
ON path_tags(key, storage_pk, path);
CREATE INDEX path_attributes_inventory_idx
ON path_attributes(value_json, storage_pk, path)
WHERE key = 'varve.inventory_id';
CREATE INDEX inventories_storage_idx
ON inventories(storage_pk, inventory_pk);
CREATE UNIQUE INDEX inventories_live_idx
ON inventories(storage_pk)
WHERE status IN (
  'pending',
  'running',
  'canceling'
);
CREATE UNIQUE INDEX inventories_location_idx
ON inventories(storage_pk, location, manifest_sha256)
WHERE location IS NOT NULL;
CREATE INDEX inventories_created_idx
ON inventories(coalesce(requested_at, imported_at) DESC, id DESC);
CREATE INDEX inventories_storage_created_idx
ON inventories(storage_pk, coalesce(requested_at, imported_at) DESC, id DESC);
CREATE TRIGGER paths_registration_insert
AFTER INSERT ON paths
BEGIN
  UPDATE storage_resources
  SET
    registration_generation = registration_generation + 1
  WHERE storage_pk = NEW.storage_pk;
END;
CREATE TRIGGER paths_registration_delete
AFTER DELETE ON paths
BEGIN
  UPDATE storage_resources
  SET
    registration_generation = registration_generation + 1
  WHERE storage_pk = OLD.storage_pk;
END;
CREATE TRIGGER paths_promote_description
AFTER UPDATE OF description ON paths
WHEN NEW.registration_method <> 'manual'
  AND NEW.description IS NOT NULL
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE registration_pk = NEW.registration_pk;
END;
CREATE TRIGGER path_tags_promote
AFTER INSERT ON path_tags
WHEN NEW.key NOT GLOB 'varve.*'
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE storage_pk = NEW.storage_pk
    AND path = NEW.path
    AND registration_method <> 'manual';
END;
CREATE TRIGGER path_attributes_promote
AFTER INSERT ON path_attributes
WHEN NEW.key NOT GLOB 'varve.*'
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE storage_pk = NEW.storage_pk
    AND path = NEW.path
    AND registration_method <> 'manual';
END;
DELETE FROM "sqlite_sequence";
INSERT INTO "sqlite_sequence" VALUES('goose_db_version',7);
INSERT INTO "sqlite_sequence" VALUES('paths',13);
COMMIT;
