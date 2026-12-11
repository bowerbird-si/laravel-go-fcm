package fcm

import "encoding/json"

// NotificationField identifies a field of [Notification] for [Notification.Clear].
type NotificationField uint8

const (
	// NotificationFieldTitle selects the notification's title.
	NotificationFieldTitle NotificationField = iota + 1
	// NotificationFieldBody selects the notification's body.
	NotificationFieldBody
	// NotificationFieldImage selects the notification's image URL.
	NotificationFieldImage
)

// Notification is what FCM displays on the device: a title, a body, and an
// image URL.
//
// PHP equivalent: NotificationChannels\Fcm\Resources\Notification.
//
// Each fluent setter returns a modified copy, leaving the receiver unchanged.
type Notification struct {
	title *string
	body  *string
	image *string
}

// NewNotification returns an empty [Notification].
//
// PHP equivalent: new Notification() / Notification::create().
func NewNotification() Notification {
	return Notification{}
}

// Title sets the notification title and returns the updated [Notification].
//
// PHP equivalent: Notification::title(?string $title).
func (n Notification) Title(title string) Notification {
	n.title = &title
	return n
}

// Body sets the notification body and returns the updated [Notification].
//
// PHP equivalent: Notification::body(?string $body).
func (n Notification) Body(body string) Notification {
	n.body = &body
	return n
}

// Image sets the notification image URL and returns the updated [Notification].
//
// PHP equivalent: Notification::image(?string $image).
func (n Notification) Image(image string) Notification {
	n.image = &image
	return n
}

// Clear empties field, matching passing null to the corresponding PHP setter.
func (n Notification) Clear(field NotificationField) Notification {
	switch field {
	case NotificationFieldTitle:
		n.title = nil
	case NotificationFieldBody:
		n.body = nil
	case NotificationFieldImage:
		n.image = nil
	}
	return n
}

// TitleValue returns the title and whether it was set.
func (n Notification) TitleValue() (string, bool) {
	if n.title == nil {
		return "", false
	}
	return *n.title, true
}

// BodyValue returns the body and whether it was set.
func (n Notification) BodyValue() (string, bool) {
	if n.body == nil {
		return "", false
	}
	return *n.body, true
}

// ImageValue returns the image URL and whether it was set.
func (n Notification) ImageValue() (string, bool) {
	if n.image == nil {
		return "", false
	}
	return *n.image, true
}

// ToObject builds the ordered JSON object as PHP's Notification::toArray()
// writes it: title, body, and image in that order, omitting null, empty, and
// "0" values.
//
// PHP equivalent: Notification::toArray().
func (n Notification) ToObject() *Object {
	obj := NewObject(
		Field{Key: "title", Value: optionalString(n.title)},
		Field{Key: "body", Value: optionalString(n.body)},
		Field{Key: "image", Value: optionalString(n.image)},
	)
	obj.Retain(func(_ string, v any) bool {
		return !isFalsy(v)
	})
	return obj
}

// ToJSON encodes [Notification.ToObject] as compact JSON without HTML escaping.
func (n Notification) ToJSON() ([]byte, error) {
	return encodeOrderedJSON(n.ToObject())
}

type storedNotification struct {
	Title *string `json:"title,omitempty"`
	Body  *string `json:"body,omitempty"`
	Image *string `json:"image,omitempty"`
}

// MarshalJSON losslessly encodes n's fields so queued notifications round-trip
// without losing empty or "0" values. Use [Notification.ToJSON] for the FCM
// payload shape matching PHP's Notification::toArray().
func (n Notification) MarshalJSON() ([]byte, error) {
	return marshalCompactNoHTML(storedNotification{
		Title: n.title,
		Body:  n.body,
		Image: n.image,
	})
}

// UnmarshalJSON restores a [Notification] encoded by [Notification.MarshalJSON].
func (n *Notification) UnmarshalJSON(data []byte) error {
	var s storedNotification
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	n.title = s.Title
	n.body = s.Body
	n.image = s.Image
	return nil
}

func optionalString(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}
