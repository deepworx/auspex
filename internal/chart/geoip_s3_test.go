package chart

import (
	"strings"
	"testing"
	"time"
)

const geoipS3Values = `
geoip:
  s3:
    enabled: true
    endpoint: https://s3.example
    region: eu-central-2
    bucket: geoip
    existingSecret: geoip-bucket
`

func TestGeoIPFromS3(t *testing.T) {
	m := render(t, requiredValues, geoipS3Values, `
geoip:
  s3:
    pollInterval: 30m
config:
  geoip:
    s3:
      request_timeout: 2m
`)
	geo := renderedConfig(t, m).GeoIP

	assertEqual(t, "geoip.s3.endpoint", geo.S3.Endpoint, "https://s3.example")
	assertEqual(t, "geoip.s3.region", geo.S3.Region, "eu-central-2")
	assertEqual(t, "geoip.s3.bucket", geo.S3.Bucket, "geoip")
	assertEqual(t, "geoip.s3.city_key", geo.S3.CityKey, "GeoLite2-City.mmdb")
	assertEqual(t, "geoip.s3.asn_key", geo.S3.ASNKey, "GeoLite2-ASN.mmdb")
	assertEqual(t, "geoip.s3.poll_interval", geo.S3.PollInterval, 30*time.Minute)
	assertEqual(t, "geoip.s3.request_timeout", geo.S3.RequestTimeout, 2*time.Minute)
	assertEqual(t, "geoip.city_database", geo.CityDatabase, "")
	assertEqual(t, "geoip.asn_database", geo.ASNDatabase, "")

	pod := deployment(t, m).Spec.Template.Spec
	for file, key := range map[string]string{
		geo.S3.AccessKeyIDFile:     "accessKeyId",
		geo.S3.SecretAccessKeyFile: "secretAccessKey",
	} {
		src, rel := mountedFile(t, pod, pod.Containers[0], file)
		if src.Secret == nil || src.Secret.SecretName != "geoip-bucket" || rel != key {
			t.Errorf("%s comes from %+v key %q, want key %s of Secret geoip-bucket", file, src, rel, key)
		}
		if !mountIsReadOnly(pod.Containers[0], file) {
			t.Errorf("%s is mounted writable", file)
		}
	}
}

func TestGeoIPFromS3NeedsNoSidecarOrVolume(t *testing.T) {
	pod := deployment(t, render(t, requiredValues, geoipS3Values)).Spec.Template.Spec

	if len(pod.Containers) != 1 {
		t.Errorf("%d containers, want only auspex", len(pod.Containers))
	}
	for _, v := range pod.Volumes {
		if v.Name == "geoip" {
			t.Errorf("GeoIP volume rendered: %+v", v)
		}
	}
}

func TestGeoIPS3SecretKeysAndObjectsAreConfigurable(t *testing.T) {
	m := render(t, requiredValues, geoipS3Values, `
geoip:
  s3:
    accessKeyIdKey: id
    secretAccessKeyKey: secret
    cityKey: maxmind/city.mmdb
    asnKey: ""
`)
	s3 := renderedConfig(t, m).GeoIP.S3
	pod := deployment(t, m).Spec.Template.Spec

	assertEqual(t, "geoip.s3.city_key", s3.CityKey, "maxmind/city.mmdb")
	assertEqual(t, "geoip.s3.asn_key", s3.ASNKey, "")
	if _, rel := mountedFile(t, pod, pod.Containers[0], s3.AccessKeyIDFile); rel != "id" {
		t.Errorf("access key comes from key %q, want id", rel)
	}
	if _, rel := mountedFile(t, pod, pod.Containers[0], s3.SecretAccessKeyFile); rel != "secret" {
		t.Errorf("secret key comes from key %q, want secret", rel)
	}
}

func TestGeoIPS3RequiresItsSettings(t *testing.T) {
	for _, setting := range []string{"endpoint", "region", "bucket", "existingSecret"} {
		t.Run(setting, func(t *testing.T) {
			out := renderError(t, requiredValues, geoipS3Values, `
geoip:
  s3:
    `+setting+`: ""
`)
			if !strings.Contains(out, "geoip.s3."+setting) {
				t.Errorf("error does not name geoip.s3.%s:\n%s", setting, out)
			}
		})
	}
}

func TestGeoIPS3RequiresAnObject(t *testing.T) {
	out := renderError(t, requiredValues, geoipS3Values, `
geoip:
  s3:
    cityKey: ""
    asnKey: ""
`)
	if !strings.Contains(out, "geoip.s3.cityKey") || !strings.Contains(out, "geoip.s3.asnKey") {
		t.Errorf("error does not name the object keys:\n%s", out)
	}
}

func TestGeoIPS3IsExclusiveWithTheOtherSources(t *testing.T) {
	for name, other := range map[string]string{
		"updater": geoipUpdaterValues,
		"volume":  geoipVolumeOn,
	} {
		t.Run(name, func(t *testing.T) {
			out := renderError(t, requiredValues, geoipS3Values, other)
			if !strings.Contains(out, "geoip.s3.enabled") {
				t.Errorf("error does not name geoip.s3.enabled:\n%s", out)
			}
		})
	}
}

func TestGeoIPAlertCoversS3Databases(t *testing.T) {
	both := renderRules(t, geoipS3Values)["AuspexGeoIPDatabaseStale"].Expr
	if !strings.Contains(both, `database=~"city|asn"`) {
		t.Errorf("expr = %q, want both databases", both)
	}

	asnOnly := renderRules(t, geoipS3Values, `
geoip:
  s3:
    cityKey: ""
`)["AuspexGeoIPDatabaseStale"].Expr
	if !strings.Contains(asnOnly, `database=~"asn"`) {
		t.Errorf("expr = %q, want only the ASN database", asnOnly)
	}
}
