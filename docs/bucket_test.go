// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package docs

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type bucketObject struct {
	key  string
	size int64
}

// bucketSnapshot reproduces the counts, rounded figures and the high-coverage
// prefix's path patterns from the December 2026 public-bucket transcript.
// Generate synthetic names and lengths, never object contents.
func bucketSnapshot() []bucketObject {
	const gib = 1 << 30
	const tib = 1 << 40
	const objectsInBucket = 477_714
	const bytesInBucket = 6968 * tib / 10
	type group struct {
		prefix string
		count  int
		bytes  int64
	}
	highCoverage := highCoverageObjects()
	var highCoverageBytes int64
	for _, obj := range highCoverage {
		highCoverageBytes += obj.size
	}
	groups := []group{
		{"data/", 8_084, 633 * tib / 10},
		{"phase1/", 21_748, 891 * tib / 10},
		{"phase3/data/", 278_931, 235025 * tib / 1000},
		{"phase3/integrated_sv_map/", 1_183, 5882 * gib / 10},
		{"technical/", 118_663, 24207 * tib / 100},
	}
	rest := group{"other/", objectsInBucket - len(highCoverage), bytesInBucket - highCoverageBytes}
	for _, g := range groups {
		rest.count -= g.count
		rest.bytes -= g.bytes
	}

	objects := make([]bucketObject, 0, objectsInBucket)
	objects = append(objects, highCoverage...)
	for _, g := range append(groups, rest) {
		first := len(objects)
		size := g.bytes / int64(g.count)
		for i := range g.count {
			key := fmt.Sprintf("%s%06d", g.prefix, i)
			objects = append(objects, bucketObject{key, size})
		}
		objects[first].size += g.bytes % int64(g.count)
		if g.prefix == "phase3/data/" {
			objects[first].key = g.prefix // Both an object and a prefix.
		}
	}
	slices.SortFunc(objects, func(a, b bucketObject) int { return strings.Compare(a.key, b.key) })
	return objects
}

// highCoverageObjects builds 6,659 synthetic keys totaling 49.3 TiB under
// 1000G_2504_high_coverage/ whose path patterns match the real bucket's summary.
func highCoverageObjects() []bucketObject {
	const mib = 1 << 20
	const gib = 1 << 30
	const tib = 1 << 40
	const root = "1000G_2504_high_coverage/"

	var objects []bucketObject
	addSeries := func(keys []string, total int64) {
		if len(keys) == 0 {
			return
		}
		each := total / int64(len(keys))
		rem := total % int64(len(keys))
		for i, key := range keys {
			size := each
			if i == 0 {
				size += rem
			}
			objects = append(objects, bucketObject{root + key, size})
		}
	}

	// Pattern 1: 2,504 paired .cram / .cram.crai files (37.6 TiB total).
	cram1 := make([]string, 2504)
	crai1 := make([]string, 2504)
	for i := range 2504 {
		errNum := 3239276 + i
		if i == 2503 {
			errNum = 3243163
		}
		var sample string
		switch i {
		case 0:
			sample = "NA06985"
		case 1:
			sample = "HG00096"
		case 2:
			sample = "NA21144"
		default:
			prefix := "HG"
			if i%2 == 1 {
				prefix = "NA"
			}
			sample = fmt.Sprintf("%s%05d", prefix, 96+i)
		}
		base := fmt.Sprintf("data/ERR%d/%s.final", errNum, sample)
		cram1[i] = base + ".cram"
		crai1[i] = base + ".cram.crai"
	}
	addSeries(cram1, 3756*tib/100)
	addSeries(crai1, 32*gib/10)

	// Pattern 2: 698 related paired .cram / .cram.crai files (10.1 TiB total).
	cram2 := make([]string, 698)
	crai2 := make([]string, 698)
	for i := range 698 {
		errNum := 3988761 + i
		var sample string
		switch i {
		case 0:
			sample = "HG00405"
		case 1:
			sample = "NA20358"
		default:
			prefix := "HG"
			if i%2 == 1 {
				prefix = "NA"
			}
			sample = fmt.Sprintf("%s%05d", prefix, 405+i)
		}
		base := fmt.Sprintf("additional_698_related/data/ERR%d/%s.final", errNum, sample)
		cram2[i] = base + ".cram"
		crai2[i] = base + ".cram.crai"
	}
	addSeries(cram2, 1008*tib/100)
	addSeries(crai2, 9165*mib/10)

	// Pattern 3: 22 paired chr1..22 recalibrated VCF files (1.5 TiB total).
	const annotDir = "working/20201028_3202_raw_GT_with_annot/20201028_CCDG_14151_B01_GRM_WGS_2020-08-05_chr"
	vcf3 := make([]string, 22)
	tbi3 := make([]string, 22)
	for i := range 22 {
		base := fmt.Sprintf("%s%d.recalibrated_variants.vcf", annotDir, i+1)
		vcf3[i] = base + ".gz"
		tbi3[i] = base + ".gz.tbi"
	}
	addSeries(vcf3, 150*tib/100)
	addSeries(tbi3, 29*mib/10)

	// Patterns 4-9: 6 smaller chr1..22 patterns totaling 176 files and 76.1 GiB.
	var l4, l5gz, l5tbi, l6, l7, l8, l9gz, l9tbi []string
	for i := range 22 {
		c := i + 1
		l4 = append(l4, fmt.Sprintf("%s%d.recalibrated_variants.annotated.txt", annotDir, c))
		l5gz = append(l5gz, fmt.Sprintf("%s%d.recalibrated_variants.annotated.vcf.gz", annotDir, c))
		l5tbi = append(l5tbi, fmt.Sprintf("%s%d.recalibrated_variants.annotated.vcf.gz.tbi", annotDir, c))
		l6 = append(l6, fmt.Sprintf("%s%d.recalibrated_variants.annotated.coding.txt", annotDir, c))
		l7 = append(l7, fmt.Sprintf("%s%d.recalibrated_variants.annotated.coding_rare.txt", annotDir, c))
		l8 = append(l8, fmt.Sprintf("%s%d.recalibrated_variants.annotated.clinical.txt", annotDir, c))
		p := fmt.Sprintf("working/20201028_3202_phased/CCDG_14151_B01_GRM_WGS_2020-08-05_chr%d.filtered.shapeit2-duohmm-phased.vcf", c)
		l9gz = append(l9gz, p+".gz")
		l9tbi = append(l9tbi, p+".gz.tbi")
	}
	addSeries(l4, 551*gib/10)
	addSeries(l5gz, 203*gib/10)
	addSeries(l5tbi, 26*mib/10)
	addSeries(l6, 354*mib)
	addSeries(l7, 343*mib)
	addSeries(l8, 8*mib)
	addSeries(l9gz, 0)
	addSeries(l9tbi, 0)

	// Outside all 9 patterns: 35 distinct files totaling 80.3 GiB.
	outside := []string{
		"1000G_2504_high_coverage.sequence.index",
		"README_2504_high_coverage.txt",
		"CHANGELOG.md",
		"LICENSE.pdf",
		"MANIFEST.json",
		"pedigree.ped",
		"samples.csv",
		"populations.tsv",
		"checksums.sha256",
		"notes.rst",
		"additional_698_related/1000G_698_related_high_coverage.sequence.index",
		"additional_698_related/README.txt",
		"additional_698_related/MANIFEST.yaml",
		"additional_698_related/pedigree.fam",
		"additional_698_related/summary.html",
		"additional_698_related/data/INDEX.csv",
		"additional_698_related/data/CHECKSUMS.md5",
		"data/INDEX.tsv",
		"data/README.md",
		"data/MANIFEST.xml",
		"working/README.txt",
		"working/LICENSE.md",
		"working/STATS.json",
		"working/20201028_3202_raw_GT_with_annot/chrX.recalibrated_variants.vcf.gz",
		"working/20201028_3202_raw_GT_with_annot/chrX.recalibrated_variants.vcf.gz.tbi",
		"working/20201028_3202_raw_GT_with_annot/chrX.recalibrated_variants.annotated.txt",
		"working/20201028_3202_raw_GT_with_annot/chrX.recalibrated_variants.annotated.vcf.gz",
		"working/20201028_3202_raw_GT_with_annot/chrX.recalibrated_variants.annotated.vcf.gz.tbi",
		"working/20201028_3202_raw_GT_with_annot/README.md",
		"working/20201028_3202_raw_GT_with_annot/HEADER.vcf",
		"working/20201028_3202_phased/chrX.filtered.vcf.gz",
		"working/20201028_3202_phased/chrX.filtered.vcf.gz.tbi",
		"working/20201028_3202_phased/README.txt",
		"working/20201028_3202_phased/PEDIGREE.ped",
		"working/20201028_3202_phased/SUMMARY.json",
	}
	addSeries(outside, 803*gib/10)
	return objects
}

type bucketStandIn struct {
	*httptest.Server
	reads atomic.Int64
}

// startBucketStandIn serves unsigned S3 LIST requests for one bucket.
func startBucketStandIn(t *testing.T, bucket string) *bucketStandIn {
	objects := bucketSnapshot()
	stand := new(bucketStandIn)
	stand.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		signed := r.Header.Get("Authorization") != "" || query.Has("X-Amz-Signature")
		w.Header().Set("Content-Type", "application/xml")

		if signed || r.Method != http.MethodGet || strings.Trim(r.URL.Path, "/") != bucket {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
			return
		}
		stand.reads.Add(1)
		fmt.Fprint(w, standInListing(bucket, objects, query))
	}))
	t.Cleanup(stand.Close)
	return stand
}

// standInListing serves one sorted page, respecting the range or continuation
// requested by the lister. The names in this fixture need no URL encoding.
func standInListing(bucket string, objects []bucketObject, query url.Values) string {
	prefix := query.Get("prefix")
	after := query.Get("marker")
	v2 := query.Get("list-type") == "2"
	if v2 {
		after = query.Get("continuation-token")
		if after == "" {
			after = query.Get("start-after")
		}
	}
	first := sort.Search(len(objects), func(i int) bool {
		return objects[i].key >= prefix && objects[i].key > after
	})
	limit := 1000
	if n, err := strconv.Atoi(query.Get("max-keys")); err == nil {
		limit = min(limit, max(n, 0))
	}
	delimiter := query.Get("delimiter")
	var rows strings.Builder
	count := 0
	last := ""
	more := false
	for _, obj := range objects[first:] {
		if !strings.HasPrefix(obj.key, prefix) {
			break
		}
		name := obj.key
		folder := false
		if delimiter != "" {
			if before, _, found := strings.Cut(name[len(prefix):], delimiter); found {
				name, folder = prefix+before+delimiter, true
			}
		}
		if name <= after || name == last {
			continue
		}
		if count == limit {
			more = true
			break
		}
		last = name
		count++
		if folder {
			fmt.Fprintf(&rows, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", name)
		} else {
			fmt.Fprintf(&rows, "<Contents><Key>%s</Key><LastModified>2016-03-23T18:12:00Z</LastModified><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>", name, obj.size)
		}
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&b, "<Name>%s</Name><Prefix>%s</Prefix><MaxKeys>%d</MaxKeys><IsTruncated>%t</IsTruncated>",
		html.EscapeString(bucket), html.EscapeString(prefix), limit, more)
	if v2 {
		fmt.Fprintf(&b, "<KeyCount>%d</KeyCount>", count)
	}
	if more {
		tag := "NextMarker"
		if v2 {
			tag = "NextContinuationToken"
		}
		fmt.Fprintf(&b, "<%s>%s</%s>", tag, last, tag)
	}
	b.WriteString(rows.String())
	b.WriteString("</ListBucketResult>")
	return b.String()
}
