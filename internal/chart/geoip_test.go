package chart

import (
	"path"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

const geoipUpdaterValues = `
geoip:
  updater:
    enabled: true
    existingSecret: maxmind
`

func TestGeoIPIsOffByDefault(t *testing.T) {
	m := render(t, requiredValues)
	geo := renderedConfig(t, m).GeoIP

	assertEqual(t, "geoip.city_database", geo.CityDatabase, "")
	assertEqual(t, "geoip.asn_database", geo.ASNDatabase, "")
	if c := container(deployment(t, m).Spec.Template.Spec, "geoipupdate"); c != nil {
		t.Error("geoipupdate sidecar rendered without geoip.updater.enabled")
	}
}

func TestGeoIPUpdaterSidecar(t *testing.T) {
	m := render(t, requiredValues, geoipUpdaterValues)
	pod := deployment(t, m).Spec.Template.Spec
	updater := container(pod, "geoipupdate")
	if updater == nil {
		t.Fatal("no geoipupdate container")
	}

	if !strings.HasPrefix(updater.Image, "ghcr.io/maxmind/geoipupdate:") {
		t.Errorf("image = %s, want ghcr.io/maxmind/geoipupdate", updater.Image)
	}
	assertEqual(t, "GEOIPUPDATE_EDITION_IDS", env(*updater, "GEOIPUPDATE_EDITION_IDS"), "GeoLite2-City GeoLite2-ASN")
	assertEqual(t, "UPDATE_INTERVAL_SECONDS", env(*updater, "UPDATE_INTERVAL_SECONDS"), "259200")
	assertEqual(t, "RETRY_INTERVAL_SECONDS", env(*updater, "RETRY_INTERVAL_SECONDS"), "3600")
	for envName, key := range map[string]string{
		"GEOIPUPDATE_ACCOUNT_ID_FILE":  "accountID",
		"GEOIPUPDATE_LICENSE_KEY_FILE": "licenseKey",
	} {
		file := env(*updater, envName)
		src, rel := mountedFile(t, pod, *updater, file)
		if src.Secret == nil || src.Secret.SecretName != "maxmind" || rel != key {
			t.Errorf("%s = %s comes from %+v key %q, want key %s of Secret maxmind", envName, file, src, rel, key)
		}
	}
	assertQuantity(t, "cpu request", updater.Resources.Requests, corev1.ResourceCPU, "10m")
	assertQuantity(t, "memory request", updater.Resources.Requests, corev1.ResourceMemory, "32Mi")
	assertQuantity(t, "memory limit", updater.Resources.Limits, corev1.ResourceMemory, "32Mi")
	if sec := updater.SecurityContext; sec == nil || sec.ReadOnlyRootFilesystem == nil || !*sec.ReadOnlyRootFilesystem {
		t.Error("geoipupdate readOnlyRootFilesystem is not true")
	}

	geo := renderedConfig(t, m).GeoIP
	dbDir := env(*updater, "GEOIPUPDATE_DB_DIR")
	for name, file := range map[string]string{"city": geo.CityDatabase, "asn": geo.ASNDatabase} {
		if file == "" {
			t.Fatalf("geoip %s database path not injected", name)
		}
		auspexSrc, auspexRel := mountedFile(t, pod, pod.Containers[0], file)
		updaterSrc, updaterRel := mountedFile(t, pod, *updater, path.Join(dbDir, path.Base(file)))
		if auspexSrc.EmptyDir == nil || updaterSrc.EmptyDir == nil || auspexRel != updaterRel {
			t.Errorf("%s database %s is not the file geoipupdate writes into %s", name, file, dbDir)
		}
		if !mountIsReadOnly(pod.Containers[0], file) {
			t.Errorf("auspex mounts %s writable", file)
		}
	}
	assertEqual(t, "city database", path.Base(geo.CityDatabase), "GeoLite2-City.mmdb")
	assertEqual(t, "asn database", path.Base(geo.ASNDatabase), "GeoLite2-ASN.mmdb")
}

func TestGeoIPUpdaterEditionsAndIntervalsAreConfigurable(t *testing.T) {
	updater := container(deployment(t, render(t, requiredValues, geoipUpdaterValues, `
geoip:
  updater:
    editions: [GeoIP2-City, GeoLite2-ASN]
    frequencyHours: 24
    retryMinutes: 15
`)).Spec.Template.Spec, "geoipupdate")
	if updater == nil {
		t.Fatal("no geoipupdate container")
	}

	assertEqual(t, "GEOIPUPDATE_EDITION_IDS", env(*updater, "GEOIPUPDATE_EDITION_IDS"), "GeoIP2-City GeoLite2-ASN")
	assertEqual(t, "UPDATE_INTERVAL_SECONDS", env(*updater, "UPDATE_INTERVAL_SECONDS"), "86400")
	assertEqual(t, "RETRY_INTERVAL_SECONDS", env(*updater, "RETRY_INTERVAL_SECONDS"), "900")
}

func TestGeoIPUpdaterRejectsIntervalsThatWouldSpin(t *testing.T) {
	for _, value := range []string{"frequencyHours", "retryMinutes"} {
		t.Run(value, func(t *testing.T) {
			out := renderError(t, requiredValues, geoipUpdaterValues, "geoip: {updater: {"+value+": 0}}")
			if !strings.Contains(out, "geoip.updater."+value) {
				t.Errorf("error does not name geoip.updater.%s:\n%s", value, out)
			}
		})
	}
}

func TestGeoIPUpdaterHasNoProbes(t *testing.T) {
	updater := container(deployment(t, render(t, requiredValues, geoipUpdaterValues)).Spec.Template.Spec, "geoipupdate")
	if updater == nil {
		t.Fatal("no geoipupdate container")
	}

	if updater.ReadinessProbe != nil || updater.LivenessProbe != nil || updater.StartupProbe != nil {
		t.Error("a probe on geoipupdate would let a failed update affect the pod")
	}
}

func TestGeoIPUpdaterRequiresSecret(t *testing.T) {
	out := renderError(t, requiredValues, `
geoip:
  updater:
    enabled: true
`)
	if !strings.Contains(out, "geoip.updater.existingSecret") {
		t.Errorf("error does not name geoip.updater.existingSecret:\n%s", out)
	}
}

func TestGeoIPFromVolume(t *testing.T) {
	m := render(t, requiredValues, `
geoip:
  volume:
    persistentVolumeClaim:
      claimName: geoip-data
  cityFile: city/current.mmdb
  asnFile: asn.mmdb
`)
	pod := deployment(t, m).Spec.Template.Spec
	geo := renderedConfig(t, m).GeoIP

	for name, tc := range map[string]struct{ file, rel string }{
		"city": {geo.CityDatabase, "city/current.mmdb"},
		"asn":  {geo.ASNDatabase, "asn.mmdb"},
	} {
		src, rel := mountedFile(t, pod, pod.Containers[0], tc.file)
		if src.PersistentVolumeClaim == nil || src.PersistentVolumeClaim.ClaimName != "geoip-data" || rel != tc.rel {
			t.Errorf("%s database %s comes from %+v at %q, want %s on PVC geoip-data", name, tc.file, src, rel, tc.rel)
		}
		if !mountIsReadOnly(pod.Containers[0], tc.file) {
			t.Errorf("%s database %s is mounted writable", name, tc.file)
		}
	}
	if container(pod, "geoipupdate") != nil {
		t.Error("geoipupdate sidecar rendered with geoip.volume")
	}
}

func TestGeoIPUpdaterAndVolumeAreExclusive(t *testing.T) {
	out := renderError(t, requiredValues, geoipUpdaterValues, `
geoip:
  volume:
    emptyDir: {}
`)
	if !strings.Contains(out, "geoip.updater.enabled") || !strings.Contains(out, "geoip.volume") {
		t.Errorf("error does not name both GeoIP options:\n%s", out)
	}
}

func container(pod corev1.PodSpec, name string) *corev1.Container {
	for i := range pod.Containers {
		if pod.Containers[i].Name == name {
			return &pod.Containers[i]
		}
	}
	return nil
}

// mountedFile resolves which volume provides file in c and the file's path
// inside that volume.
func mountedFile(t *testing.T, pod corev1.PodSpec, c corev1.Container, file string) (corev1.VolumeSource, string) {
	t.Helper()
	if mount := mountOf(c, file); mount != nil {
		for _, v := range pod.Volumes {
			if v.Name != mount.Name {
				continue
			}
			rel := strings.TrimPrefix(file, strings.TrimSuffix(mount.MountPath, "/")+"/")
			for _, item := range itemsOf(v.VolumeSource) {
				if item.Path == rel {
					return v.VolumeSource, item.Key
				}
			}
			return v.VolumeSource, rel
		}
	}
	t.Fatalf("container %s mounts nothing at %s", c.Name, file)
	return corev1.VolumeSource{}, ""
}

func mountOf(c corev1.Container, file string) *corev1.VolumeMount {
	for i, mount := range c.VolumeMounts {
		if mount.SubPath == "" && strings.HasPrefix(file, strings.TrimSuffix(mount.MountPath, "/")+"/") {
			return &c.VolumeMounts[i]
		}
	}
	return nil
}

func mountIsReadOnly(c corev1.Container, file string) bool {
	mount := mountOf(c, file)
	return mount != nil && mount.ReadOnly
}

func itemsOf(src corev1.VolumeSource) []corev1.KeyToPath {
	switch {
	case src.Secret != nil:
		return src.Secret.Items
	case src.ConfigMap != nil:
		return src.ConfigMap.Items
	}
	return nil
}
