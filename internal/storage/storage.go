package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// gpxTimeout limits how long storing or deleting one GPX file can take.
const gpxTimeout = 30 * time.Second

func newClient() *s3.Client {
	return s3.New(s3.Options{
		Region:       os.Getenv("DO_SPACES_REGION"),
		Credentials:  aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(os.Getenv("DO_SPACES_KEY"), os.Getenv("DO_SPACES_SECRET"), "")),
		BaseEndpoint: aws.String(os.Getenv("DO_SPACES_ENDPOINT")),
		UsePathStyle: true,
	})
}

func publicURL(objectKey string) string {
	return fmt.Sprintf("https://%s.%s.digitaloceanspaces.com/%s",
		os.Getenv("DO_SPACES_BUCKET"),
		os.Getenv("DO_SPACES_REGION"),
		objectKey,
	)
}

func putObject(body io.Reader, objectKey, contentType string) (string, error) {
	_, err := newClient().PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:      aws.String(os.Getenv("DO_SPACES_BUCKET")),
		Key:         aws.String(objectKey),
		Body:        body,
		ContentType: aws.String(contentType),
		ACL:         "public-read",
	})
	if err != nil {
		return "", err
	}
	return publicURL(objectKey), nil
}

// UploadAvatar uploads a multipart file to Spaces and returns the public URL.
func UploadAvatar(file multipart.File, filename, contentType string) (string, error) {
	return putObject(file, fmt.Sprintf("avatars/%s", filename), contentType)
}

// CopyFromURL downloads an image from srcURL and uploads it to Spaces under filename.
func CopyFromURL(srcURL, filename string) (string, error) {
	resp, err := http.Get(srcURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "image/jpeg"
	}

	return putObject(bytes.NewReader(data), fmt.Sprintf("avatars/%s", filename), ct)
}

// UploadGPX stores a GPX file under a new random key, which it returns. The file
// is private, because it can say more about the rider than Wivvus shows.
func UploadGPX(file io.ReadSeeker) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gpxTimeout)
	defer cancel()
	key := fmt.Sprintf("gpx/%s.gpx", rand.Text())
	_, err := newClient().PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(os.Getenv("DO_SPACES_BUCKET")),
		Key:         aws.String(key),
		Body:        file,
		ContentType: aws.String("application/gpx+xml"),
		ACL:         types.ObjectCannedACLPrivate,
	})
	if err != nil {
		// The file may have been stored even so, or may still be. The key is in
		// the error so that it can be found in the logs.
		DeleteGPX(key)
		return "", fmt.Errorf("%s: %w", key, err)
	}
	return key, nil
}

// DeleteGPX deletes GPX files that are no longer used, in the background so that
// slow storage doesn't delay the response. Failures are only logged, as the files
// are private and nothing refers to them any more.
func DeleteGPX(keys ...string) {
	if len(keys) == 0 {
		return
	}
	client, bucket := newClient(), os.Getenv("DO_SPACES_BUCKET")
	go func() {
		for _, key := range keys {
			if err := deleteObject(client, bucket, key); err != nil {
				log.Printf("failed to delete unused GPX file %s: %v", key, err)
			}
		}
	}()
}

func deleteObject(client *s3.Client, bucket, key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gpxTimeout)
	defer cancel()
	_, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	return err
}
