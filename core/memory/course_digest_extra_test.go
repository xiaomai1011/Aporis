package memory

import (
	"testing"
	"time"
)

func TestCourseDigestKMeansFormsRecallEquallyWithoutKNN(t *testing.T) {
	base := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)
	km := digestTestEntry("km", "ml2", "s1", "t-km", "K-Means", "K-Means 的 K 怎么定？", "可以用肘部法。", base)
	kmLower := digestTestEntry("kml", "ml2", "s2", "t-km2", "聚类", "kmeans 初始化要注意什么？", "多次随机初始化。", base.Add(time.Minute))
	knn := digestTestEntry("knn", "ml2", "s3", "t-knn", "KNN", "KNN 的 K 怎么选？", "用交叉验证。", base.Add(2*time.Minute))
	d := BuildCourseDigest([]NotebookEntry{km, kmLower, knn})

	for _, q := range []string{"K-Means", "kmeans", "KMeans"} {
		got := d.Recall([]string{"ml2"}, "", "t-km", q, 5)
		if !hasDigestID(got, "km") || !hasDigestID(got, "kml") {
			t.Fatalf("query %q should recall K-Means and kmeans entries: %v", q, digestIDs(got))
		}
		if hasDigestID(got, "knn") {
			t.Fatalf("query %q must not recall KNN: %v", q, digestIDs(got))
		}
	}
	got := d.Recall([]string{"ml2"}, "", "t-knn", "KNN", 5)
	if !hasDigestID(got, "knn") || hasDigestID(got, "km") || hasDigestID(got, "kml") {
		t.Fatalf("KNN query should only recall KNN: %v", digestIDs(got))
	}
}
